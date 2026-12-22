package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"golang.org/x/crypto/ssh"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// A robot passes between its vendor and RLark by what its model's Addon
// publishes for it, beside the uplink setup of its class: idle.sh, settle.sh,
// resume.sh, release.sh and restore.sh run on its computer, release-entry.sh on its entry device.
// Each is run as root and knows its model; RLark does not. Neither way
// restarts the robot or touches its motors: a returned robot keeps its node's
// components, stopped, and its node leaves the cluster; taken over again it
// starts them and registers anew.
const (
	handoverDirectory = "bootstrap/handover/"

	// RobotKeptAnnotation is, on the NodeAdmission of a robot its vendor holds, that it kept its node's components.
	RobotKeptAnnotation = "station.rlark.io/robot-kept"
	// robotKeptOperation is, on a takeover, that the robot's components are only started.
	robotKeptOperation = "station.rlark.io/robot-kept"
	// HandoverOwedAnnotation is, on the NodeAdmission of a robot returned while it did not answer (MachineAdmit.Offline),
	// when: its handover on the robot (Park) is owed, and HeldRobotReconciler has it done once the robot answers again.
	// robotOfflineOperation marks that return's NodeOperation, which runs without the robot.
	HandoverOwedAnnotation = "station.rlark.io/handover-owed"
	robotOfflineOperation  = "station.rlark.io/robot-offline"
	// installSpecOperation is, on a takeover, what the robot's node was installed from, as its resume.sh said.
	installSpecOperation = "station.rlark.io/node-install-spec"
)

// ErrVendorBusy stops a handover the vendor's software, or a user of the robot, does not let go for.
var ErrVendorBusy = errors.New("the vendor's software has the robot")

// runHandover runs a handover script and answers the values it prints. A script that says what is in the way is an error.
func (d *InstallerJoinDriver) runHandover(ctx context.Context, class *stationv1alpha1.NodeClass, machine *ssh.Client, sudo []byte, name, before string) (map[string]string, error) {
	if class.Spec.Uplink == nil {
		return nil, fmt.Errorf("%w: NodeClass %s names no Addon that hands its robots over", ErrNodeStageUnavailable, class.Name)
	}
	script, err := d.published(class.Spec.Uplink.Setup.Addon, handoverDirectory+name)
	if err != nil {
		return nil, fmt.Errorf("read %s of addon %s: %w", handoverDirectory+name, class.Spec.Uplink.Setup.Addon, err)
	}
	output, err := RunNodeSudoScript(ctx, machine, before+string(script), sudo)
	if err != nil {
		return nil, fmt.Errorf("run %s on the machine: %w", name, err)
	}
	said := map[string]string{}
	for _, line := range strings.Split(string(output), "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			said[key] = value
		}
	}
	if said["busy"] != "" {
		return nil, fmt.Errorf("%w: %s", ErrVendorBusy, said["busy"])
	}
	return said, nil
}

// idle is done when the vendor's software lets go of the robot, which is
// RLark's from here on. One that is a management Node already is wanted as it
// is: nothing is lowered or raised. A machine joined for RLark straight away is
// no Node yet and is wanted ready, as any robot that just joined.
func (d *InstallerJoinDriver) idle(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := d.dialRobot(ctx, op, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	_, err = d.take(ctx, op, class, node, sudo)
	if apierrors.IsConflict(err) {
		return false, "", nil
	}
	return err == nil, "", err
}

// take lets the vendor's software go and makes the robot RLark's. A write of
// its holder that lost to another writer of the NodeAdmission is a conflict
// its caller looks at again at handoverPoll, as hold does.
func (d *InstallerJoinDriver) take(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, node *ssh.Client, sudo []byte) (power string, err error) {
	said, err := d.runHandover(ctx, class, node, sudo, "idle.sh", "")
	if err != nil {
		return "", err
	}
	log.FromContext(ctx).Info("the vendor's software let go", "robot", op.Spec.NodeName, "took", said["took"])
	now := d.Now().UTC()
	power = fmt.Sprintf("%s.%d", said["power"], now.UnixMilli())
	record, _ := json.Marshal(map[string]string{"desired": said["power"], "by": "takeover (" + op.Spec.RequestedBy + ")", "at": now.Format(time.RFC3339)})
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"labels":      map[string]string{robotPowerLabel: power},
		"annotations": map[string]string{robotPowerSetAnnotation: string(record)}}})
	// No management Node yet (joined for RLark straight away): s1u-robot's power service wants it ready.
	if err := d.Writer.Patch(ctx, managementNode(op.Namespace, op.Spec.NodeName), client.RawPatch(types.MergePatchType, patch)); err != nil && !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("write the power the robot is wanted at: %w", err)
	}
	return power, setRobotHolder(ctx, d.Reader, d.Writer, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, RobotHeldRLark, false)
}

// resume takes over a robot that kept its components. One that has them no
// longer is joined in full the next time it is asked for.
func (d *InstallerJoinDriver) resume(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := d.dialRobot(ctx, op, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	power, err := d.take(ctx, op, class, node, sudo)
	if apierrors.IsConflict(err) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	said, err := d.runHandover(ctx, class, node, sudo, "resume.sh", "POWER="+power+"\n")
	if err != nil {
		return false, "", err
	}
	if said["gone"] != "" {
		if err := setRobotHolder(ctx, d.Reader, d.Writer, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, RobotHeldVendor, false); err != nil {
			return false, "", err
		}
		return false, "", fmt.Errorf("%w: the robot no longer has its node's components (%s); take it over again and it is installed anew", ErrInstallerFailed, said["gone"])
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{installSpecOperation: said["install-spec"]}}})
	if err := d.Writer.Patch(ctx, op, client.RawPatch(types.MergePatchType, patch)); err != nil {
		return false, "", fmt.Errorf("record what the robot was installed from: %w", err)
	}
	return true, "", nil
}

// declare says on the Node a resumed robot registered what it was installed from (resume.sh), as the installer does
// (bootstrap/lib.sh, node_install): its return deleted the Node that said so, and nothing was installed since. The uid
// makes the patch conditional: it lands on the Node VerifyNode found, or fails.
func (d *InstallerJoinDriver) declare(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	member, err := d.Members.Client(ctx, op.Spec.ClusterID)
	if err != nil {
		return false, "", fmt.Errorf("connect member cluster: %w", err)
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"uid": op.Status.NodeUID, "annotations": map[string]string{
		"rlark.io/node-install-spec": op.Annotations[installSpecOperation], "rlark.io/node-install-state": "ok"}}})
	if _, err := member.CoreV1().Nodes().Patch(ctx, op.Spec.NodeName, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return false, "", fmt.Errorf("declare what the node was installed from: %w", err)
	}
	return true, op.Status.NodeUID, nil
}

// settle is done when the robot's kubelet runs with what its model's Addon made of the machine.
func (d *InstallerJoinDriver) settle(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := d.dialRobot(ctx, op, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	said, err := d.runHandover(ctx, class, node, sudo, "settle.sh", "")
	return err == nil && said["wait"] == "", op.Status.NodeUID, err
}

// park gives both of the robot's computers back to its vendor.
func (d *InstallerJoinDriver) park(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, entryConfig, err := d.dialRobot(ctx, op, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	entry, err := DialNodeSSH(ctx, entryConfig)
	if err != nil {
		return false, "", err
	}
	defer entry.Close()
	entrySudo := sudoPassword(ctx, entry, accounts.entry)
	// What uses the robot keeps it, and the entry device's part with it: the computer first.
	if _, err := d.runHandover(ctx, class, node, sudo, "release.sh", ""); err != nil {
		return false, "", err
	}
	if _, err := d.runHandover(ctx, class, entry, entrySudo, "release-entry.sh", ""); err != nil {
		return false, "", err
	}
	if _, err := d.runHandover(ctx, class, node, sudo, "restore.sh", ""); err != nil {
		return false, "", err
	}
	return true, "", nil
}

// dialRobot logs in to a robot's computer for a change of hands, and says how its entry device is reached. A robot
// whose entry device no longer answers on the site's network (it took another address there) is reached through its
// tunnel, which it keeps in either hands, and the entry device through the computer, whose default route it is.
func (d *InstallerJoinDriver) dialRobot(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (*ssh.Client, []byte, NodeSSHConfig, error) {
	type dialed struct {
		node  *ssh.Client
		sudo  []byte
		entry NodeSSHConfig
		err   error
	}
	results := make(chan dialed, 2)
	go func() {
		node, sudo, _, err := dialNode(ctx, class, accounts, at)
		results <- dialed{node, sudo, entryConfig(class, accounts, at), err}
	}()
	// An entry device that answers does so well within entryHeadStart; one that left its address takes the relay's
	// whole timeout to say so, so the tunnel is tried beside it from then on, and the first login is used.
	headStart := time.NewTimer(entryHeadStart)
	defer headStart.Stop()
	var failed error
	tunnel := false
	for pending := 1; pending > 0; {
		select {
		case <-headStart.C:
		case got := <-results:
			pending--
			if got.err == nil {
				go func(late int) { // a login that comes after is not used
					for ; late > 0; late-- {
						if other := <-results; other.err == nil {
							other.node.Close()
						}
					}
				}(pending)
				return got.node, got.sudo, got.entry, nil
			}
			unreachable := errors.Is(got.err, ErrSSHJumpUnreachable)
			if failed == nil || !unreachable {
				failed = got.err // the entry device's own refusal says more than a dead route
			}
			if !unreachable && !tunnel {
				return nil, nil, NodeSSHConfig{}, got.err
			}
		}
		if !tunnel {
			tunnel, pending = true, pending+1
			go func() {
				entry := entryConfig(class, accounts, at)
				node, sudo, err := d.dialNodeTunnel(ctx, op, class, accounts, at, &entry)
				results <- dialed{node, sudo, entry, err}
			}()
		}
	}
	return nil, nil, NodeSSHConfig{}, failed
}

// entryHeadStart is how long the login through the entry device is waited for before its tunnel is tried beside it.
const entryHeadStart = 1500 * time.Millisecond

// dialNodeTunnel logs in to the computer at its tunnel address and points entry at the entry device behind it.
func (d *InstallerJoinDriver) dialNodeTunnel(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress, entry *NodeSSHConfig) (*ssh.Client, []byte, error) {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := d.Reader.Get(ctx, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, admission); err != nil {
		return nil, nil, fmt.Errorf("read NodeAdmission %s: %w", op.Spec.Admission, err)
	}
	if admission.Status.Address == "" {
		return nil, nil, fmt.Errorf("%w: and the robot has no tunnel address", ErrSSHJumpUnreachable)
	}
	host := class.Spec.Access.Node
	tunnel := NodeSSHConfig{Address: net.JoinHostPort(admission.Status.Address, strconv.Itoa(int(host.Port))), User: host.User,
		HostKeyFingerprint: at.NodeHostKey, Password: accounts.node, HostKeyAlgorithms: classHostKeyAlgorithms}
	node, err := DialNodeSSH(ctx, tunnel)
	if err != nil {
		// Neither way in answers: the robot is not there (off, unplugged), which a return can go on without.
		var mismatch *SSHHostKeyMismatchError
		if !errors.Is(err, ErrSSHCredentialRejected) && !errors.As(err, &mismatch) {
			err = fmt.Errorf("%w: %v", ErrSSHJumpUnreachable, err)
		}
		return nil, nil, fmt.Errorf("the entry device does not answer and neither does the tunnel: %w", err)
	}
	route, err := RunNodeSSHStream(ctx, node, "ip -4 route show default", nil)
	fields := strings.Fields(string(route))
	if err != nil || len(fields) < 3 || fields[1] != "via" {
		node.Close()
		return nil, nil, fmt.Errorf("read the computer's default route to its entry device: %q %v", route, err)
	}
	entry.Address, entry.Via, entry.Jump = net.JoinHostPort(fields[2], strconv.Itoa(int(class.Spec.Access.Entry.Port))), "", &tunnel
	return node, sudoPassword(ctx, node, accounts.sudo), nil
}

// hold makes the returned robot its vendor's, whose reports are HeldRobotReconciler's from here on. A return without
// the robot leaves its handover owed; one with it pays what was owed.
func (d *InstallerJoinDriver) hold(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	name := types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}
	err := setRobotHolder(ctx, d.Reader, d.Writer, name, RobotHeldVendor, true)
	if err == nil {
		err = setHandoverOwed(ctx, d.Reader, d.Writer, name, op.Annotations[robotOfflineOperation] != "", d.Now())
	}
	if apierrors.IsConflict(err) {
		return false, "", nil
	}
	return err == nil, "", err
}

func setHandoverOwed(ctx context.Context, reader client.Reader, writer client.Writer, name types.NamespacedName, owed bool, now time.Time) error {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := reader.Get(ctx, name, admission); err != nil {
		return fmt.Errorf("read NodeAdmission %s: %w", name.Name, err)
	}
	if owed == (admission.Annotations[HandoverOwedAnnotation] != "") {
		return nil
	}
	if owed {
		if admission.Annotations == nil {
			admission.Annotations = map[string]string{}
		}
		admission.Annotations[HandoverOwedAnnotation] = now.UTC().Format(time.RFC3339)
	} else {
		delete(admission.Annotations, HandoverOwedAnnotation)
	}
	if err := writer.Update(ctx, admission); err != nil {
		return fmt.Errorf("write the owed handover of %s: %w", name.Name, err)
	}
	return nil
}

// setRobotHolder writes who holds a robot on its NodeAdmission, as one of the
// machine's own labels, and whether it has its node's components kept.
func setRobotHolder(ctx context.Context, reader client.Reader, writer client.Writer, name types.NamespacedName, holder string, kept bool) error {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := reader.Get(ctx, name, admission); err != nil {
		return fmt.Errorf("read NodeAdmission %s: %w", name.Name, err)
	}
	if admission.Spec.Labels[RobotHolderLabel] == holder && (holder == RobotHeldRLark || kept == (admission.Annotations[RobotKeptAnnotation] != "")) {
		return nil
	}
	if admission.Spec.Labels == nil {
		admission.Spec.Labels = map[string]string{}
	}
	if admission.Annotations == nil {
		admission.Annotations = map[string]string{}
	}
	admission.Spec.Labels[RobotHolderLabel] = holder
	// A takeover that stops on its way is asked for again with them: they go only when they are found gone.
	if kept {
		admission.Annotations[RobotKeptAnnotation] = "true"
	} else if holder == RobotHeldVendor {
		delete(admission.Annotations, RobotKeptAnnotation)
	}
	own := strings.FieldsFunc(admission.Annotations[machineLabelsAnnotation], func(r rune) bool { return r == ',' })
	if !slices.Contains(own, RobotHolderLabel) {
		own = append(own, RobotHolderLabel)
	}
	slices.Sort(own)
	admission.Annotations[machineLabelsAnnotation] = strings.Join(own, ",")
	if err := writer.Update(ctx, admission); err != nil {
		return fmt.Errorf("write the holder of %s: %w", name.Name, err)
	}
	return nil
}
