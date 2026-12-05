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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
)

// ErrVendorBusy stops a handover the vendor's software, or a user of the robot, does not let go for.
var ErrVendorBusy = errors.New("the vendor's software has the robot")

func (d *InstallerJoinDriver) handover(class *stationv1alpha1.NodeClass, name string) (string, error) {
	if class.Spec.Uplink == nil {
		return "", fmt.Errorf("%w: NodeClass %s names no Addon that hands its robots over", ErrNodeStageUnavailable, class.Name)
	}
	script, err := d.published(class.Spec.Uplink.Setup.Addon, handoverDirectory+name)
	if err != nil {
		return "", fmt.Errorf("read %s of addon %s: %w", handoverDirectory+name, class.Spec.Uplink.Setup.Addon, err)
	}
	return string(script), nil
}

// runHandover runs a handover script and answers the values it prints. A script that says what is in the way is an error.
func (d *InstallerJoinDriver) runHandover(ctx context.Context, class *stationv1alpha1.NodeClass, machine *ssh.Client, sudo []byte, name, before string) (map[string]string, error) {
	script, err := d.handover(class, name)
	if err != nil {
		return nil, err
	}
	output, err := RunNodeSudoScript(ctx, machine, before+script, sudo)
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
// RLark's from here on and wanted as it is: nothing is lowered or raised.
func (d *InstallerJoinDriver) idle(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	_, err = d.take(ctx, op, class, node, sudo)
	return err == nil, "", err
}

func (d *InstallerJoinDriver) take(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, node *ssh.Client, sudo []byte) (power string, err error) {
	said, err := d.runHandover(ctx, class, node, sudo, "idle.sh", "")
	if err != nil {
		return "", err
	}
	now := d.now().UTC()
	power = fmt.Sprintf("%s.%d", said["power"], now.Unix())
	record, _ := json.Marshal(map[string]string{"desired": said["power"], "by": "takeover (" + op.Spec.RequestedBy + ")", "at": now.Format(time.RFC3339)})
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"labels":      map[string]string{robotPowerLabel: power},
		"annotations": map[string]string{robotPowerSetAnnotation: string(record)}}})
	managed := &unstructured.Unstructured{}
	managed.SetGroupVersionKind(rlarkNodeGVK)
	managed.SetNamespace(op.Namespace)
	managed.SetName(op.Spec.NodeName)
	if err := d.Writer.Patch(ctx, managed, client.RawPatch(types.MergePatchType, patch)); err != nil {
		return "", fmt.Errorf("write the power the robot is wanted at: %w", err)
	}
	return power, setRobotHolder(ctx, d.Reader, d.Writer, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, RobotHeldRLark, false)
}

// resume takes over a robot that kept its components. One that has them no
// longer is joined in full the next time it is asked for.
func (d *InstallerJoinDriver) resume(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	power, err := d.take(ctx, op, class, node, sudo)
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
	return true, "", nil
}

// declareInstallScript writes the installer's pair of annotations (bootstrap/lib.sh, node_install) from what the
// installer left on the machine, with the kubelet's own credentials.
const declareInstallScript = `set -eu
PATH=/opt/rlark/bin:$PATH
B=` + installerStage + `
kubectl --kubeconfig /etc/kubernetes/kubelet.conf annotate node %s --overwrite "rlark.io/node-install-spec=$(cat $B/tag).$(cat /etc/rlark/node-install)" rlark.io/node-install-state=ok >/dev/null
`

// declare says on the Node a resumed robot registered what it was installed from: its return deleted the Node that
// said so, and nothing was installed since.
func (d *InstallerJoinDriver) declare(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	if _, err := RunNodeSudoScript(ctx, node, fmt.Sprintf(declareInstallScript, op.Spec.NodeName), sudo); err != nil {
		return false, "", fmt.Errorf("declare what the node was installed from: %w", err)
	}
	return true, op.Status.NodeUID, nil
}

// settle is done when the robot's kubelet runs with what its model's Addon made of the machine.
func (d *InstallerJoinDriver) settle(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	said, err := d.runHandover(ctx, class, node, sudo, "settle.sh", "")
	return err == nil && said["wait"] == "", op.Status.NodeUID, err
}

// park gives both of the robot's computers back to its vendor.
func (d *InstallerJoinDriver) park(ctx context.Context, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	entry, entrySudo, err := dialEntry(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer entry.Close()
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

// hold makes the returned robot its vendor's, whose reports are HeldRobotReconciler's from here on.
func (d *InstallerJoinDriver) hold(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
	err := setRobotHolder(ctx, d.Reader, d.Writer, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, RobotHeldVendor, true)
	if apierrors.IsConflict(err) {
		return false, "", nil
	}
	return err == nil, "", err
}
