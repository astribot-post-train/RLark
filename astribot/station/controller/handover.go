package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
// resume.sh, release.sh and restore.sh run on its computer (idle.sh and restore.sh after vendor.sh, what the two know
// of the vendor's software), release-entry.sh on its entry device.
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

// runHandover runs before and the named handover scripts as one, and answers the values they print. A script that says
// what is in the way is an error.
func (d *InstallerJoinDriver) runHandover(
	ctx context.Context, class *stationv1alpha1.NodeClass, machine *ssh.Client, sudo []byte, before string, names ...string,
) (map[string]string, error) {
	if class.Spec.Uplink == nil {
		return nil, fmt.Errorf("%w: NodeClass %s names no Addon that hands its robots over", ErrNodeStageUnavailable, class.Name)
	}
	script := before
	for _, name := range names {
		text, err := d.published(class.Spec.Uplink.Setup.Addon, handoverDirectory+name)
		if err != nil {
			return nil, fmt.Errorf("read %s of addon %s: %w", handoverDirectory+name, class.Spec.Uplink.Setup.Addon, err)
		}
		script += string(text)
	}
	output, err := RunNodeSudoScript(ctx, machine, script, sudo)
	if err != nil {
		return nil, fmt.Errorf("run %s on the machine: %w", names[len(names)-1], err)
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

// handover is a robot RLark is logged in to for a change of its hands.
type handover struct {
	driver   *InstallerJoinDriver
	op       *stationv1alpha1.NodeOperation
	class    *stationv1alpha1.NodeClass
	computer *ssh.Client
	sudo     []byte
}

// changeHands logs in to the robot and carries out a stage of a change of hands on it (Idle, Resume, Settle or Park).
func (d *InstallerJoinDriver) changeHands(
	ctx context.Context, op *stationv1alpha1.NodeOperation, stage string, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress,
) (done bool, nodeUID string, err error) {
	computer, sudo, entry, err := d.dialRobot(ctx, op, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer computer.Close()
	robot := handover{driver: d, op: op, class: class, computer: computer, sudo: sudo}
	switch stage {
	case stageIdle:
		_, err = robot.take(ctx)
	case stageResume:
		err = robot.resume(ctx)
	case stagePark:
		err = robot.park(ctx, entry, accounts.entry)
	case stageSettle:
		done, err = robot.settled(ctx)
		return done, op.Status.NodeUID, err
	}
	return err == nil, "", err
}

// run runs handover scripts on the robot's computer.
func (h handover) run(ctx context.Context, before string, names ...string) (map[string]string, error) {
	return h.driver.runHandover(ctx, h.class, h.computer, h.sudo, before, names...)
}

// take is done when the vendor's software lets go of the robot, which is
// RLark's from here on. One that is a management Node already is wanted at the
// power it has: nothing is lowered or raised. A machine joined for RLark
// straight away is no Node yet and is wanted ready, as any robot that just joined.
func (h handover) take(ctx context.Context) (power string, err error) {
	said, err := h.run(ctx, "", "vendor.sh", "idle.sh")
	if err != nil {
		return "", err
	}
	log.FromContext(ctx).Info("the vendor's software let go", "robot", h.op.Spec.NodeName, "took", said["took"])
	now := h.driver.Now().UTC()
	power = fmt.Sprintf("%s.%d", said["power"], now.UnixMilli())
	record, _ := json.Marshal(map[string]string{"desired": said["power"], "by": "takeover (" + h.op.Spec.RequestedBy + ")", "at": now.Format(time.RFC3339)})
	node := managementNode(h.op.Namespace, h.op.Spec.NodeName)
	unset := node.DeepCopy()
	node.Labels = map[string]string{robotPowerLabel: power}
	node.Annotations = map[string]string{robotPowerSetAnnotation: string(record)}
	// No management Node yet (joined for RLark straight away): s1u-robot's power service wants it ready.
	if err := h.driver.Writer.Patch(ctx, node, client.MergeFrom(unset)); err != nil && !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("write the power the robot is wanted at: %w", err)
	}
	return power, h.heldBy(ctx, RobotHeldRLark)
}

// heldBy writes on the robot's admission who holds it.
func (h handover) heldBy(ctx context.Context, holder string) error {
	name := types.NamespacedName{Namespace: h.op.Namespace, Name: h.op.Spec.Admission}
	return setRobotHolder(ctx, h.driver.Reader, h.driver.Writer, name, holder, false)
}

// resume takes over a robot that kept its components. One that has them no
// longer is joined in full the next time it is asked for.
func (h handover) resume(ctx context.Context) error {
	power, err := h.take(ctx)
	if err != nil {
		return err
	}
	said, err := h.run(ctx, "POWER="+power+"\n", "resume.sh")
	if err != nil {
		return err
	}
	if said["gone"] != "" {
		if err := h.heldBy(ctx, RobotHeldVendor); err != nil {
			return err
		}
		return fmt.Errorf("%w: the robot no longer has its node's components (%s); take it over again and it is installed anew", ErrInstallerFailed, said["gone"])
	}
	unrecorded := h.op.DeepCopy()
	metav1.SetMetaDataAnnotation(&h.op.ObjectMeta, installSpecOperation, said["install-spec"])
	if err := h.driver.Writer.Patch(ctx, h.op, client.MergeFrom(unrecorded)); err != nil {
		return fmt.Errorf("record what the robot was installed from: %w", err)
	}
	return nil
}

// settled says whether the robot's kubelet runs with what its model's Addon made of the machine.
func (h handover) settled(ctx context.Context) (bool, error) {
	said, err := h.run(ctx, "", "settle.sh")
	return err == nil && said["wait"] == "", err
}

// park gives both of the robot's computers back to its vendor.
func (h handover) park(ctx context.Context, entryConfig NodeSSHConfig, entryPassword []byte) error {
	entry, err := DialNodeSSH(ctx, entryConfig)
	if err != nil {
		return err
	}
	defer entry.Close()
	entrySudo := sudoPassword(ctx, entry, entryPassword)
	// What uses the robot keeps it, and the entry device's part with it: the computer first.
	if _, err := h.run(ctx, "", "release.sh"); err != nil {
		return err
	}
	if _, err := h.driver.runHandover(ctx, h.class, entry, entrySudo, "", "release-entry.sh"); err != nil {
		return err
	}
	_, err = h.run(ctx, "", "vendor.sh", "restore.sh")
	return err
}

// declare says on the Node a resumed robot registered what it was installed from (resume.sh), as the installer does
// (bootstrap/lib.sh, node_install): its return deleted the Node that said so, and nothing was installed since. The uid
// makes the patch conditional: it lands on the Node VerifyNode found, or fails.
func (d *InstallerJoinDriver) declare(ctx context.Context, op *stationv1alpha1.NodeOperation) (done bool, nodeUID string, err error) {
	member, err := d.Members.Client(ctx, op.Spec.ClusterID)
	if err != nil {
		return false, "", fmt.Errorf("connect member cluster: %w", err)
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"uid": op.Status.NodeUID,
		"annotations": map[string]string{
			"rlark.io/node-install-spec":  op.Annotations[installSpecOperation],
			"rlark.io/node-install-state": "ok",
		},
	}})
	if _, err := member.CoreV1().Nodes().Patch(ctx, op.Spec.NodeName, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return false, "", fmt.Errorf("declare what the node was installed from: %w", err)
	}
	return true, op.Status.NodeUID, nil
}

// hold makes the returned robot its vendor's, whose reports are HeldRobotReconciler's from here on. A return without
// the robot leaves its handover owed; one with it pays what was owed.
func (d *InstallerJoinDriver) hold(ctx context.Context, op *stationv1alpha1.NodeOperation) (done bool, nodeUID string, err error) {
	name := types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}
	err = updateRobotAdmission(ctx, d.Reader, d.Writer, name, func(admission *stationv1alpha1.NodeAdmission) {
		holdRobot(admission, RobotHeldVendor, true)
		oweHandover(admission, op.Annotations[robotOfflineOperation] != "", d.Now())
	})
	return err == nil, "", err
}
