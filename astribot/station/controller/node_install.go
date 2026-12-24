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
	"strings"
	"sync"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"golang.org/x/crypto/ssh"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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

// machineStage is one pass of a stage that logs in to the operation's machine.
type machineStage struct {
	*InstallerJoinDriver
	classMachine
	op *stationv1alpha1.NodeOperation
}

func (d *InstallerJoinDriver) Execute(ctx context.Context, op *stationv1alpha1.NodeOperation, stage string) (done bool, nodeUID string, err error) {
	// Hold only writes the NodeAdmission: it reads neither the class nor its passwords.
	if stage == stageHold {
		return d.hold(ctx, op)
	}
	machine, err := d.Access.machine(ctx, op.Spec.NodeClass, MachineAddress{
		Entry:        op.Spec.SSH.Jump.Address,
		EntryHostKey: op.Spec.SSH.Jump.HostKeyFingerprint,
		Via:          op.Spec.SSH.Jump.Via,
		NodeHostKey:  op.Spec.SSH.HostKeyFingerprint,
	})
	if err != nil {
		return false, "", err
	}
	defer machine.accounts.clear()
	s := machineStage{InstallerJoinDriver: d, classMachine: machine, op: op}
	switch stage {
	case stagePreflight:
		if isRejoin(op) {
			return s.rejoin(ctx)
		}
		return s.preflight(ctx)
	case stageUplink:
		return s.uplink(ctx)
	case stagePush:
		return s.push(ctx)
	case stageInstall:
		return s.install(ctx)
	case stageVerifyAddons:
		done, err = d.addonsReady(ctx, op, machine.class.Spec.Addons)
		return done, op.Status.NodeUID, err
	case stageRotateEntryHostKey:
		return s.rotateEntryHostKey(ctx)
	case stageIdle:
		return s.idle(ctx)
	case stageResume:
		return s.resume(ctx)
	case stageDeclare:
		return d.declare(ctx, op)
	case stageSettle:
		return s.settle(ctx)
	case stagePark:
		return s.park(ctx)
	}
	return false, "", fmt.Errorf("%w: %s", ErrNodeStageUnavailable, stage)
}

func (s machineStage) admissionName() types.NamespacedName {
	return types.NamespacedName{Namespace: s.op.Namespace, Name: s.op.Spec.Admission}
}

func (s machineStage) admission(ctx context.Context) (*stationv1alpha1.NodeAdmission, error) {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := s.Reader.Get(ctx, s.admissionName(), admission); err != nil {
		return nil, fmt.Errorf("read NodeAdmission %s: %w", s.op.Spec.Admission, err)
	}
	return admission, nil
}

// preflight checks that the installer can run on the machine.
func (s machineStage) preflight(ctx context.Context) (done bool, nodeUID string, err error) {
	node, sudo, _, err := s.dialNode(ctx)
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
func (s machineStage) uplink(ctx context.Context) (done bool, nodeUID string, err error) {
	if s.class.Spec.Uplink == nil {
		return true, "", nil
	}
	setup := s.class.Spec.Uplink.Setup
	script, err := s.published(setup.Addon, setup.Path)
	if err != nil {
		return false, "", fmt.Errorf("read the uplink setup %s of addon %s: %w", setup.Path, setup.Addon, err)
	}
	entry, sudo, err := s.dialEntry(ctx)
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
func (s machineStage) push(ctx context.Context) (done bool, nodeUID string, err error) {
	file, digest, err := s.bundle(s.op.Spec.Holder == RobotHeldVendor)
	if err != nil {
		return false, "", err
	}
	node, sudo, _, err := s.dialNode(ctx)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	have, err := RunNodeSudoScript(ctx, node, withVariables(installObservationScript, "WITH_INSTALLER", "true"), sudo)
	if err != nil {
		return false, "", fmt.Errorf("read the installer on the machine: %w", err)
	}
	seen := parseInstallObservation(have)
	if seen.Installer == digest {
		return true, "", nil
	}
	// A machine that is this node already is sent nothing: its join installs nothing.
	if seen.Node == s.op.Spec.NodeName && seen.Operation != string(s.op.UID) {
		_, joined, err := findNode(ctx, s.Members, s.op)
		if joined != nil || err != nil {
			return joined != nil, "", err
		}
	}
	bundle, err := os.Open(file)
	if err != nil {
		return false, "", fmt.Errorf("open the installer: %w", err)
	}
	defer bundle.Close()
	if _, err := RunNodeSudoStream(ctx, node, withVariables(receiveInstallerScript, "DIGEST", digest), sudo, bundle); err != nil {
		return false, "", fmt.Errorf("send the installer to the machine: %w", err)
	}
	return false, "", nil
}

// install runs the installer once. What the machine says of an installer
// that has run is read; a run whose end is unknown is never started again.
func (s machineStage) install(ctx context.Context) (done bool, nodeUID string, err error) {
	node, sudo, _, err := s.dialNode(ctx)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	output, err := RunNodeSudoScript(ctx, node, installObservationScript, sudo)
	if err != nil {
		return false, "", fmt.Errorf("read the machine's installation: %w", err)
	}
	seen := parseInstallObservation(output)
	ranHere := seen.Operation == string(s.op.UID)
	held := s.op.Spec.Holder == RobotHeldVendor // it becomes no node: its installer's end is the stage's
	switch {
	case seen.Running:
		return false, "", nil
	case held && ranHere && seen.Result == "0":
		return true, "", nil
	case seen.Node != "" && seen.Node != s.op.Spec.NodeName:
		return false, "", fmt.Errorf("%w: it is node %s", ErrNodeAlreadyConfigured, seen.Node)
	case !held && seen.Node != "" && (!ranHere || seen.Result == "0"):
		return s.existingNode(ctx, node, sudo, seen)
	case ranHere && seen.Result != "":
		return false, "", fmt.Errorf("%w: %s", ErrInstallerFailed, seen.Failed)
	case ranHere:
		return false, "", ErrJoinOutcomeUnknown
	}
	return false, "", s.startInstaller(ctx, node, sudo)
}

// existingNode answers for a machine that is the operation's node already: done
// with its UID, or reset when the node was removed while it could not be reached.
func (s machineStage) existingNode(ctx context.Context, node *ssh.Client, sudo []byte, seen installObservation) (done bool, nodeUID string, err error) {
	_, joined, err := findNode(ctx, s.Members, s.op)
	switch {
	case err != nil:
		return false, "", err
	case joined != nil:
		return true, string(joined.UID), nil
	case seen.Operation == string(s.op.UID):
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
func (s machineStage) startInstaller(ctx context.Context, node *ssh.Client, sudo []byte) error {
	ca, err := os.ReadFile(s.CAFile)
	if err != nil {
		return fmt.Errorf("read Station API's CA: %w", err)
	}
	code, err := s.issueCode(ctx)
	if err != nil {
		return err
	}
	// The code reaches the machine inside this script, on the connection's
	// stdin: it is in no command line and no log.
	start := withVariables(startInstallerScript,
		"OPERATION", string(s.op.UID),
		"RLARK_SERVER", s.StationAPI,
		"RLARK_CODE", code,
		"RLARK_HOLDER", s.op.Spec.Holder,
		"STATION_API_CA", strings.TrimRight(string(ca), "\n"))
	if _, err := RunNodeSudoScript(ctx, node, start, sudo); err != nil {
		return fmt.Errorf("start the installer: %w", err)
	}
	return nil
}

// issueCode opens the node's admission for a new code, which only the machine is told.
func (s machineStage) issueCode(ctx context.Context) (string, error) {
	admission, err := s.admission(ctx)
	if err != nil {
		return "", err
	}
	code := strings.ToLower(rand.Text())[:24]
	hash, now := sha256.Sum256([]byte(code)), metav1.NewTime(s.Now())
	spec := &admission.Spec
	spec.CodeHash, spec.ExpiresAt = hex.EncodeToString(hash[:]), metav1.NewTime(now.Add(time.Hour))
	spec.PublicKey, spec.RedeemedAt = "", nil
	spec.IssuedBy, spec.IssuedAt = s.op.Spec.RequestedBy, &now
	if err := s.Writer.Update(ctx, admission); err != nil {
		return "", fmt.Errorf("give NodeAdmission %s its code: %w", s.op.Spec.Admission, err)
	}
	return code, nil
}
