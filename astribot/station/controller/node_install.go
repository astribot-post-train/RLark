package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/sshlogin"
	"golang.org/x/crypto/ssh"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// installerStages are the stages of a Join that redeems a NodeAdmission: the
// machine is installed by the installer an operator's typed command runs.
var installerStages = []string{stagePreflight, stageUplink, stagePush, stageInstall, stageVerifyNode, stageVerifyRLark, stageVerifyAddons, stageRotateEntryHostKey}

var (
	//go:embed scripts/start-installer.sh
	startInstallerScript string
	//go:embed scripts/stale-node-reset.sh
	staleNodeResetScript string
)

// addonNameLabel is LabelAddonName of apps/rlark/pkg/addons: the cluster
// agent puts it on every object an Addon renders, its DaemonSets among them.
// An Addon's pods carry what its own manifests give them, so they are found
// through the DaemonSet's selector.
const addonNameLabel = "rlark.io/addon-name"

var (
	ErrInstallerFailed        = errors.New("the installer failed on the machine")
	ErrJoinOutcomeUnknown     = errors.New("join attempt exists but node identity cannot be verified")
	ErrNodeAlreadyConfigured  = errors.New("node already has Kubernetes configuration")
	ErrRejoinStateUnavailable = errors.New("existing node rejoin state is unavailable")
)

// InstallerJoinDriver joins a machine of a NodeClass without anybody at the
// machine: it logs in through the machine's entry device with the accounts
// of the class, lets the machine out (the class's uplink setup), sends the
// installer and runs it with a code it gives the machine's NodeAdmission.
// From the redemption on the machine is admitted exactly as one whose
// operator typed the command.
type InstallerJoinDriver struct {
	Reader  client.Reader
	Writer  client.Client
	Access  NodeClassAccess
	Members NodeMemberClientSource
	// BundleFile is the installer as a tar (bootstrap/build.sh).
	BundleFile string
	// AddonsDirs hold what the addons publish, one directory per addon: the built-in addons' as this program's
	// image carries them, then the site's own. A class's uplink.setup names a file of the first that has it.
	AddonsDirs []string
	// StationAPI is the URL the machine reaches Station API at before it has
	// a tunnel, CAFile the certificate it verifies it with.
	StationAPI, CAFile string
	Now                func() time.Time

	// digests are those of the installer with its images and without them.
	mu      sync.Mutex
	digests map[bool]string
}

func (d *InstallerJoinDriver) Execute(ctx context.Context, op *stationv1alpha1.NodeOperation, stage string) (bool, string, error) {
	// Hold only writes the NodeAdmission: it reads neither the class nor its passwords.
	if stage == stageHold {
		return d.hold(ctx, op)
	}
	class, accounts, err := d.Access.class(ctx, op.Spec.NodeClass)
	if err != nil {
		return false, "", err
	}
	defer accounts.clear()
	at := MachineAddress{Entry: op.Spec.SSH.Jump.Address, EntryHostKey: op.Spec.SSH.Jump.HostKeyFingerprint, Via: op.Spec.SSH.Jump.Via, NodeHostKey: op.Spec.SSH.HostKeyFingerprint}
	if isRejoin(op) {
		return d.rejoin(ctx, op, class, accounts, at)
	}
	switch stage {
	case stageIdle:
		return d.idle(ctx, op, class, accounts, at)
	case stageResume:
		return d.resume(ctx, op, class, accounts, at)
	case stageDeclare:
		return d.declare(ctx, op)
	case stageSettle:
		return d.settle(ctx, op, class, accounts, at)
	case stagePark:
		return d.park(ctx, op, class, accounts, at)
	case stagePreflight:
		return d.preflight(ctx, class, accounts, at)
	case stageUplink:
		return d.uplink(ctx, class, accounts, at)
	case stagePush:
		return d.push(ctx, op, class, accounts, at)
	case stageInstall:
		return d.install(ctx, op, class, accounts, at)
	case stageVerifyAddons:
		done, err := d.addonsReady(ctx, op, class.Spec.Addons)
		return done, op.Status.NodeUID, err
	case stageRotateEntryHostKey:
		return d.rotateEntryHostKey(ctx, op, class, accounts, at)
	}
	return false, "", fmt.Errorf("%w: %s", ErrNodeStageUnavailable, stage)
}

// preflight checks that the installer can run on the machine.
func (d *InstallerJoinDriver) preflight(ctx context.Context, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	if _, err := RunNodeSudoScript(ctx, node, "command -v tar >/dev/null && command -v systemd-run >/dev/null && modprobe wireguard", sudo); err != nil {
		return false, "", fmt.Errorf("the machine needs tar, systemd and a kernel with wireguard: %w", err)
	}
	return true, "", nil
}

// uplink runs the class's uplink setup on the entry device.
func (d *InstallerJoinDriver) uplink(ctx context.Context, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	if class.Spec.Uplink == nil {
		return true, "", nil
	}
	setup := class.Spec.Uplink.Setup
	script, err := d.published(setup.Addon, setup.Path)
	if err != nil {
		return false, "", fmt.Errorf("read the uplink setup %s of addon %s: %w", setup.Path, setup.Addon, err)
	}
	entry, sudo, err := dialEntry(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer entry.Close()
	if _, err := RunNodeSudoScript(ctx, entry, string(script), sudo); err != nil {
		return false, "", fmt.Errorf("run the uplink setup on the entry device: %w", err)
	}
	return true, "", nil
}

// push sends the installer to the machine unless it has it; done when it has.
func (d *InstallerJoinDriver) push(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	file, digest, err := d.bundle(op.Spec.Holder == RobotHeldVendor)
	if err != nil {
		return false, "", err
	}
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	have, err := RunNodeSudoScript(ctx, node, installObservationScript+"echo \"installer=$(sha256sum $B/installer.tar 2>/dev/null | cut -d' ' -f1)\"\n", sudo)
	if err != nil {
		return false, "", fmt.Errorf("read the installer on the machine: %w", err)
	}
	seen := parseInstallObservation(have)
	if seen.Installer == digest {
		return true, "", nil
	}
	// A machine that is this node already is sent nothing: its join installs nothing.
	if seen.Node == op.Spec.NodeName && seen.Operation != string(op.UID) {
		_, joined, err := findNode(ctx, d.Members, op)
		if joined != nil || err != nil {
			return joined != nil, "", err
		}
	}
	bundle, err := os.Open(file)
	if err != nil {
		return false, "", fmt.Errorf("open the installer: %w", err)
	}
	defer bundle.Close()
	if _, err := RunNodeSudoStream(ctx, node, "DIGEST="+digest+"\n"+receiveInstallerScript, sudo, bundle); err != nil {
		return false, "", fmt.Errorf("send the installer to the machine: %w", err)
	}
	return false, "", nil
}

// addonsReady says whether every Addon the class names has a ready pod of
// one of its DaemonSets on the node.
func (d *InstallerJoinDriver) addonsReady(ctx context.Context, op *stationv1alpha1.NodeOperation, addons []string) (bool, error) {
	if len(addons) == 0 {
		return true, nil
	}
	member, err := d.Members.Client(ctx, op.Spec.ClusterID)
	if err != nil {
		return false, fmt.Errorf("connect member cluster: %w", err)
	}
	for _, addon := range addons {
		sets, err := member.AppsV1().DaemonSets(metav1.NamespaceAll).List(ctx, metav1.ListOptions{LabelSelector: addonNameLabel + "=" + addon})
		if err != nil {
			return false, fmt.Errorf("list the DaemonSets of Addon %s: %w", addon, err)
		}
		ready := false
		for _, set := range sets.Items {
			setReady, err := readyOn(ctx, member, set, op.Spec.NodeName)
			if err != nil {
				return false, fmt.Errorf("list the pods of Addon %s: %w", addon, err)
			}
			ready = ready || setReady
		}
		if !ready {
			return false, nil
		}
	}
	return true, nil
}

// readyOn says whether the DaemonSet has a ready pod on the node.
func readyOn(ctx context.Context, member kubernetes.Interface, set appsv1.DaemonSet, nodeName string) (bool, error) {
	pods, err := member.CoreV1().Pods(set.Namespace).List(ctx, metav1.ListOptions{LabelSelector: metav1.FormatLabelSelector(set.Spec.Selector), FieldSelector: "spec.nodeName=" + nodeName})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(pods.Items, func(pod corev1.Pod) bool {
		// The field selector again: not every API in front of a cluster filters by it.
		return pod.Spec.NodeName == nodeName && pod.DeletionTimestamp == nil && slices.ContainsFunc(pod.Status.Conditions, func(condition corev1.PodCondition) bool {
			return condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue
		})
	}), nil
}

// published reads a file an addon publishes, in the first of the directories that holds it.
func (d *InstallerJoinDriver) published(addon, name string) ([]byte, error) {
	for _, directory := range d.AddonsDirs {
		root, err := os.OpenRoot(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		data, err := root.ReadFile(filepath.Join(addon, name))
		_ = root.Close()
		if !errors.Is(err, os.ErrNotExist) {
			return data, err
		}
	}
	return nil, os.ErrNotExist
}

// install runs the installer once. What the machine says of an installer
// that has run is read; a run whose end is unknown is never started again.
func (d *InstallerJoinDriver) install(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	output, err := RunNodeSudoScript(ctx, node, installObservationScript, sudo)
	if err != nil {
		return false, "", fmt.Errorf("read the machine's installation: %w", err)
	}
	seen := parseInstallObservation(output)
	ranHere := seen.Operation == string(op.UID)
	held := op.Spec.Holder == RobotHeldVendor // it becomes no node: its installer's end is the stage's
	switch {
	case seen.Running:
		return false, "", nil
	case held && ranHere && seen.Result == "0":
		return true, "", nil
	case seen.Node != "" && seen.Node != op.Spec.NodeName:
		return false, "", fmt.Errorf("%w: it is node %s", ErrNodeAlreadyConfigured, seen.Node)
	case !held && seen.Node != "" && (!ranHere || seen.Result == "0"):
		return d.existingNode(ctx, op, node, sudo, seen)
	case ranHere && seen.Result != "":
		return false, "", fmt.Errorf("%w: %s", ErrInstallerFailed, seen.Failed)
	case ranHere:
		return false, "", ErrJoinOutcomeUnknown
	}
	return false, "", d.startInstaller(ctx, op, node, sudo)
}

// existingNode answers for a machine that is node op names already: done
// with its UID, or reset when the node was removed while it could not be reached.
func (d *InstallerJoinDriver) existingNode(ctx context.Context, op *stationv1alpha1.NodeOperation, node *ssh.Client, sudo []byte, seen installObservation) (bool, string, error) {
	_, joined, err := findNode(ctx, d.Members, op)
	switch {
	case err != nil:
		return false, "", err
	case joined != nil:
		return true, string(joined.UID), nil
	case seen.Operation == string(op.UID):
		return false, "", fmt.Errorf("%w: its cluster has no node %s", ErrNodeAlreadyConfigured, seen.Node)
	}
	// The node was removed while the machine could not be reached:
	// what it kept of the node goes, and it is installed anew.
	if _, err := RunNodeSudoScript(ctx, node, staleNodeResetScript, sudo); err != nil {
		return false, "", fmt.Errorf("reset what the machine kept of removed node %s: %w", seen.Node, err)
	}
	return false, "", nil
}

// startInstaller gives the node's admission a new code and starts the
// installer with it on the machine.
func (d *InstallerJoinDriver) startInstaller(ctx context.Context, op *stationv1alpha1.NodeOperation, node *ssh.Client, sudo []byte) error {
	ca, err := os.ReadFile(d.CAFile)
	if err != nil {
		return fmt.Errorf("read Station API's CA: %w", err)
	}
	code := strings.ToLower(rand.Text())[:24]
	hash := sha256.Sum256([]byte(code))
	admission := &stationv1alpha1.NodeAdmission{}
	if err := d.Reader.Get(ctx, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, admission); err != nil {
		return fmt.Errorf("read NodeAdmission %s: %w", op.Spec.Admission, err)
	}
	now := metav1.NewTime(d.Now())
	admission.Spec.CodeHash, admission.Spec.ExpiresAt = hex.EncodeToString(hash[:]), metav1.NewTime(now.Add(time.Hour))
	admission.Spec.PublicKey, admission.Spec.RedeemedAt = "", nil
	admission.Spec.IssuedBy, admission.Spec.IssuedAt = op.Spec.RequestedBy, &now
	if err := d.Writer.Update(ctx, admission); err != nil {
		return fmt.Errorf("give NodeAdmission %s its code: %w", op.Spec.Admission, err)
	}
	// The code reaches the machine inside this script, on the connection's
	// stdin: it is in no command line and no log.
	start := fmt.Sprintf("OPERATION=%s\nRLARK_SERVER=%s\nRLARK_CODE=%s\nRLARK_HOLDER=%s\nSTATION_API_CA=%s\n", sshlogin.Quote(string(op.UID)), sshlogin.Quote(d.StationAPI),
		sshlogin.Quote(code), sshlogin.Quote(op.Spec.Holder), sshlogin.Quote(strings.TrimRight(string(ca), "\n"))) + startInstallerScript
	if _, err := RunNodeSudoScript(ctx, node, start, sudo); err != nil {
		return fmt.Errorf("start the installer: %w", err)
	}
	return nil
}
