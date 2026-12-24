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
func (d *InstallerJoinDriver) runHandover(ctx context.Context, class *stationv1alpha1.NodeClass, machine *ssh.Client, sudo []byte, before string, names ...string) (map[string]string, error) {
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

// idle is done when the vendor's software lets go of the robot, which is
// RLark's from here on. One that is a management Node already is wanted as it
// is: nothing is lowered or raised. A machine joined for RLark straight away is
// no Node yet and is wanted ready, as any robot that just joined.
func (d *InstallerJoinDriver) idle(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	robot, err := d.dialRobot(ctx, op, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer robot.close()
	_, err = d.take(ctx, op, class, robot.node, robot.sudo)
	return err == nil, "", err
}

// take lets the vendor's software go and makes the robot RLark's.
func (d *InstallerJoinDriver) take(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, node *ssh.Client, sudo []byte) (power string, err error) {
	said, err := d.runHandover(ctx, class, node, sudo, "", "vendor.sh", "idle.sh")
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
	robot, err := d.dialRobot(ctx, op, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer robot.close()
	power, err := d.take(ctx, op, class, robot.node, robot.sudo)
	if err != nil {
		return false, "", err
	}
	said, err := d.runHandover(ctx, class, robot.node, robot.sudo, "POWER="+power+"\n", "resume.sh")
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
	robot, err := d.dialRobot(ctx, op, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer robot.close()
	said, err := d.runHandover(ctx, class, robot.node, robot.sudo, "", "settle.sh")
	return err == nil && said["wait"] == "", op.Status.NodeUID, err
}

// park gives both of the robot's computers back to its vendor.
func (d *InstallerJoinDriver) park(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	robot, err := d.dialRobot(ctx, op, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer robot.close()
	entry, err := DialNodeSSH(ctx, robot.entry)
	if err != nil {
		return false, "", err
	}
	defer entry.Close()
	entrySudo := sudoPassword(ctx, entry, accounts.entry)
	// What uses the robot keeps it, and the entry device's part with it: the computer first.
	if _, err := d.runHandover(ctx, class, robot.node, robot.sudo, "", "release.sh"); err != nil {
		return false, "", err
	}
	if _, err := d.runHandover(ctx, class, entry, entrySudo, "", "release-entry.sh"); err != nil {
		return false, "", err
	}
	if _, err := d.runHandover(ctx, class, robot.node, robot.sudo, "", "vendor.sh", "restore.sh"); err != nil {
		return false, "", err
	}
	return true, "", nil
}

// hold makes the returned robot its vendor's, whose reports are HeldRobotReconciler's from here on. A return without
// the robot leaves its handover owed; one with it pays what was owed.
func (d *InstallerJoinDriver) hold(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	name := types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}
	err := updateRobotAdmission(ctx, d.Reader, d.Writer, name, func(admission *stationv1alpha1.NodeAdmission) {
		holdRobot(admission, RobotHeldVendor, true)
		oweHandover(admission, op.Annotations[robotOfflineOperation] != "", d.Now())
	})
	return err == nil, "", err
}
