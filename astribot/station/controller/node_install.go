package controller

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"
	"github.com/rlinf/rlark/astribot/station/sshlogin"
	"golang.org/x/crypto/ssh"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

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

// Installer is what a machine of a NodeClass is joined with without anybody
// at the machine: it is logged in to through its entry device with the
// accounts of the class, let out (the class's uplink setup), sent the
// installer, which runs with a code the machine's NodeAdmission is given.
// From the redemption on the machine is admitted exactly as one whose
// operator typed the command.
type Installer struct {
	// BundleFile is the installer as a tar (bootstrap/build.sh).
	BundleFile string
	// AddonsDirs hold what the addons publish, one directory per addon: the built-in addons' as this program's
	// image carries them, then the site's own. A class's uplink.setup names a file of the first that has it.
	AddonsDirs []string
	// StationAPI is the URL the machine reaches Station API at before it has
	// a tunnel, CAFile the certificate it verifies it with.
	StationAPI, CAFile string

	mu                          sync.Mutex
	digest, digestWithoutImages string // of the installer; empty until computed
}

// machineStage is one pass of a stage that logs in to the operation's machine.
type machineStage struct {
	*NodeLifecycleExecutor
	classMachine
	op *stationv1alpha1.NodeOperation
}

// onMachine is a stage on the operation's machine, with the accounts of its class.
func onMachine(work func(machineStage, context.Context) (done bool, err error)) stageRun {
	return ofNode(func(e *NodeLifecycleExecutor, ctx context.Context, op *stationv1alpha1.NodeOperation) (done bool, err error) {
		s, err := e.machineStage(ctx, op)
		if err != nil {
			return false, err
		}
		defer s.accounts.clear()
		return work(s, ctx)
	})
}

// onNode is a stage that is logged in to the computer behind the entry device throughout, and says which Node it finds
// the machine to be.
func onNode(run func(machineStage, context.Context, *ssh.Client, []byte) (done bool, nodeUID string, err error)) stageRun {
	return func(e *NodeLifecycleExecutor, ctx context.Context, op *stationv1alpha1.NodeOperation) (done bool, nodeUID string, err error) {
		s, err := e.machineStage(ctx, op)
		if err != nil {
			return false, "", err
		}
		defer s.accounts.clear()
		node, sudo, _, err := s.dialNode(ctx)
		if err != nil {
			return false, "", err
		}
		defer node.Close()
		return run(s, ctx, node, sudo)
	}
}

// machineStage reads how the operation's machine is logged in to; the caller clears its accounts.
func (e *NodeLifecycleExecutor) machineStage(ctx context.Context, op *stationv1alpha1.NodeOperation) (machineStage, error) {
	machine, err := e.Access.machine(ctx, op.Spec.NodeClass, MachineAddress{
		Entry:        op.Spec.SSH.Jump.Address,
		EntryHostKey: op.Spec.SSH.Jump.HostKeyFingerprint,
		Via:          op.Spec.SSH.Jump.Via,
		NodeHostKey:  op.Spec.SSH.HostKeyFingerprint,
	})
	return machineStage{NodeLifecycleExecutor: e, classMachine: machine, op: op}, err
}

func (s machineStage) admissionName() types.NamespacedName {
	return types.NamespacedName{Namespace: s.op.Namespace, Name: s.op.Spec.Admission}
}

func (s machineStage) admission(ctx context.Context) (*stationv1alpha1.NodeAdmission, error) {
	return readAdmission(ctx, s.Reader, s.op.Namespace, s.op.Spec.Admission)
}

// canInstall checks that the installer can run on the machine.
func (s machineStage) canInstall(ctx context.Context, node *ssh.Client, sudo []byte) (done bool, nodeUID string, err error) {
	const check = "command -v tar >/dev/null && command -v systemd-run >/dev/null && modprobe wireguard"
	if _, err := RunNodeSudoScript(ctx, node, check, sudo); err != nil {
		return false, "", fmt.Errorf("the machine needs tar, systemd and a kernel with wireguard: %w", err)
	}
	return true, "", nil
}

// uplink runs the class's uplink setup on the entry device.
func (s machineStage) uplink(ctx context.Context) (done bool, err error) {
	if s.class.Spec.Uplink == nil {
		return true, nil
	}
	setup := s.class.Spec.Uplink.Setup
	script, err := s.Installer.published(setup.Addon, setup.Path)
	if err != nil {
		return false, fmt.Errorf("read the uplink setup %s of addon %s: %w", setup.Path, setup.Addon, err)
	}
	entry, sudo, err := s.dialEntry(ctx)
	if err != nil {
		return false, err
	}
	defer entry.Close()
	if _, err := RunNodeSudoScript(ctx, entry, string(script), sudo); err != nil {
		return false, fmt.Errorf("run the uplink setup on the entry device: %w", err)
	}
	return true, nil
}

// published reads a file an addon publishes, in the first of the directories that holds it.
func (i *Installer) published(addon, name string) ([]byte, error) {
	for _, directory := range i.AddonsDirs {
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

// push sends the installer to the machine unless it has it; done when it has.
func (s machineStage) push(ctx context.Context) (done bool, err error) {
	file, sum, err := s.Installer.bundle(s.op.Spec.Holder == stationv1alpha1.RobotHeldVendor)
	if err != nil {
		return false, err
	}
	node, sudo, _, err := s.dialNode(ctx)
	if err != nil {
		return false, err
	}
	defer node.Close()
	seen, err := observeInstall(ctx, node, sudo, true)
	if err != nil {
		return false, fmt.Errorf("read the installer on the machine: %w", err)
	}
	if seen.Installer == sum {
		return true, nil
	}
	// A machine that is this node already is sent nothing: its join installs nothing.
	if seen.Node == s.op.Spec.NodeName && seen.Operation != string(s.op.UID) {
		_, joined, err := findNode(ctx, s.Members, s.op)
		if joined != nil || err != nil {
			return joined != nil, err
		}
	}
	bundle, err := os.Open(file)
	if err != nil {
		return false, fmt.Errorf("open the installer: %w", err)
	}
	defer bundle.Close()
	if _, err := RunNodeSudoStream(ctx, node, sshlogin.Assign("DIGEST", sum)+receiveInstallerScript, sudo, bundle); err != nil {
		return false, fmt.Errorf("send the installer to the machine: %w", err)
	}
	return false, nil
}

// install runs the installer once. What the machine says of an installer
// that has run is read; a run whose end is unknown is never started again.
func (s machineStage) install(ctx context.Context, node *ssh.Client, sudo []byte) (done bool, nodeUID string, err error) {
	seen, err := observeInstall(ctx, node, sudo, false)
	if err != nil {
		return false, "", fmt.Errorf("read the machine's installation: %w", err)
	}
	if seen.Running {
		return false, "", nil
	}
	ranHere, succeeded := seen.Operation == string(s.op.UID), seen.Result == "0"
	staysVendors := s.op.Spec.Holder == stationv1alpha1.RobotHeldVendor
	if staysVendors && ranHere && succeeded {
		return true, "", nil // it becomes no node: its installer's end is the stage's
	}
	if seen.Node != "" && seen.Node != s.op.Spec.NodeName {
		return false, "", fmt.Errorf("%w: it is node %s", ErrNodeAlreadyConfigured, seen.Node)
	}
	becameNode := seen.Node != "" && !staysVendors
	switch {
	case becameNode && (succeeded || !ranHere):
		return s.existingNode(ctx, node, sudo, seen)
	case !ranHere:
		return false, "", s.startInstaller(ctx, node, sudo)
	case seen.Result == "":
		return false, "", ErrJoinOutcomeUnknown
	}
	return false, "", fmt.Errorf("%w: %s", ErrInstallerFailed, seen.Failed)
}

// existingNode answers for a machine that is the operation's node already: done
// with its UID, or reset when the node was removed while it could not be reached.
func (s machineStage) existingNode(
	ctx context.Context, node *ssh.Client, sudo []byte, seen installObservation,
) (done bool, nodeUID string, err error) {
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
	reset := sshlogin.Assign("STOP_KUBELET", "true") + staleNodeResetScript + kubeadmResetScript
	if _, err := RunNodeSudoScript(ctx, node, reset, sudo); err != nil {
		return false, "", fmt.Errorf("reset what the machine kept of removed node %s: %w", seen.Node, err)
	}
	return false, "", nil
}

// startInstaller gives the node's admission a new code and starts the
// installer with it on the machine.
func (s machineStage) startInstaller(ctx context.Context, node *ssh.Client, sudo []byte) error {
	ca, err := os.ReadFile(s.Installer.CAFile)
	if err != nil {
		return fmt.Errorf("read Station API's CA: %w", err)
	}
	code, err := s.issueCode(ctx)
	if err != nil {
		return err
	}
	// The code reaches the machine inside this script, on the connection's
	// stdin: it is in no command line and no log.
	start := sshlogin.Assign(
		"OPERATION", string(s.op.UID),
		"RLARK_SERVER", s.Installer.StationAPI,
		"RLARK_CODE", code,
		"RLARK_HOLDER", s.op.Spec.Holder,
		"STATION_API_CA", strings.TrimRight(string(ca), "\n"),
	) + startInstallerScript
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
	now := metav1.NewTime(s.Now())
	spec := &admission.Spec
	spec.CodeHash, spec.ExpiresAt = digest.Hex([]byte(code)), metav1.NewTime(now.Add(time.Hour))
	spec.PublicKey, spec.RedeemedAt = "", nil
	spec.IssuedBy, spec.IssuedAt = s.op.Spec.RequestedBy, &now
	if err := s.Management.Update(ctx, admission); err != nil {
		return "", fmt.Errorf("give NodeAdmission %s its code: %w", s.op.Spec.Admission, err)
	}
	return code, nil
}
