package controller

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"k8s.io/apimachinery/pkg/types"
)

// A robot passes between its vendor and RLark by what its model's Addon
// publishes for it, beside the uplink setup of its class: idle.sh and
// restart.sh and release.sh run on its computer, release-entry.sh on its entry
// device. Each is run as root and knows its model; RLark does not.
const handoverDirectory = "bootstrap/handover/"

// robotRestartLimit is how long a robot may take to come back from its restart.
const robotRestartLimit = 15 * time.Minute

// ErrVendorBusy stops a handover the vendor's software does not let go for.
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

// onNode runs a handover script on the machine's computer and answers what it says is in the way, if anything.
func (d *InstallerJoinDriver) onNode(ctx context.Context, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress, name, before string) (string, error) {
	script, err := d.handover(class, name)
	if err != nil {
		return "", err
	}
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return "", err
	}
	defer node.Close()
	output, err := RunNodeSudoScript(ctx, node, before+script, sudo)
	if err != nil {
		return "", fmt.Errorf("run %s on the machine: %w", name, err)
	}
	for _, line := range strings.Split(string(output), "\n") {
		if why, busy := strings.CutPrefix(strings.TrimSpace(line), "busy="); busy && why != "" {
			return why, nil
		}
	}
	return "", nil
}

// reach logs in to both of the machine's computers: a robot that cannot be
// logged in to is not taken out of its cluster.
func (d *InstallerJoinDriver) reach(ctx context.Context, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	for _, name := range []string{"release.sh", "release-entry.sh", "restart.sh"} {
		if _, err := d.handover(class, name); err != nil {
			return false, "", err
		}
	}
	entry, _, err := dialEntry(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	_ = entry.Close()
	node, _, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	return true, "", node.Close()
}

// idle is done when the vendor's software lets go of the robot, which is RLark's from here on.
func (d *InstallerJoinDriver) idle(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	why, err := d.onNode(ctx, class, accounts, at, "idle.sh", "")
	if err != nil {
		return false, "", err
	}
	if why != "" {
		return false, "", fmt.Errorf("%w: %s", ErrVendorBusy, why)
	}
	err = setRobotHolder(ctx, d.Reader, d.Writer, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, RobotHeldRLark)
	return err == nil, "", err
}

// release takes back what RLark placed on the robot, once its node has left its cluster.
func (d *InstallerJoinDriver) release(ctx context.Context, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	script, err := d.handover(class, "release-entry.sh")
	if err != nil {
		return false, "", err
	}
	entry, sudo, err := dialEntry(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer entry.Close()
	if _, err := RunNodeSudoScript(ctx, entry, script, sudo); err != nil {
		return false, "", fmt.Errorf("run release-entry.sh on the entry device: %w", err)
	}
	_, err = d.onNode(ctx, class, accounts, at, "release.sh", "")
	return err == nil, "", err
}

// restart restarts the robot once and is done when it has come back. The
// robot is its vendor's from here on: its admission was redeemed anew just
// now, so its record passes from the node it was to what it is.
func (d *InstallerJoinDriver) restart(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if problem := machineProblem(err); problem == stationv1alpha1.MachineNodeUnreachable || problem == stationv1alpha1.MachineEntryUnreachable {
		return false, "", nil // it is restarting
	}
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	asked := "/var/lib/rlark/handover/restart-" + string(op.UID)
	output, err := RunNodeSudoScript(ctx, node, fmt.Sprintf(`f=%s
boot=$(cat /proc/sys/kernel/random/boot_id)
if [ ! -e $f ]; then echo new
elif [ "$(cat $f)" != "$boot" ]; then rm -f $f; echo restarted
elif [ $(($(date +%%s) - $(stat -c %%Y $f))) -gt %d ]; then echo late
fi`, asked, int(robotRestartLimit.Seconds())), sudo)
	if err != nil {
		return false, "", fmt.Errorf("read the machine's boot: %w", err)
	}
	switch strings.TrimSpace(string(output)) {
	case "restarted":
		return true, "", nil
	case "late":
		return false, "", fmt.Errorf("the robot has not restarted %s after it was asked to: restart it on the vendor's page", robotRestartLimit)
	case "new":
		if err := setRobotHolder(ctx, d.Reader, d.Writer, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, RobotHeldVendor); err != nil {
			return false, "", err
		}
		why, err := d.onNode(ctx, class, accounts, at, "restart.sh", fmt.Sprintf("mkdir -p %s; cat /proc/sys/kernel/random/boot_id > %s\n", path.Dir(asked), asked))
		if why != "" {
			return false, "", fmt.Errorf("%w: %s", ErrVendorBusy, why)
		}
		// The machine that goes down cuts the connection that asked it to: the next pass sees.
		if err != nil && machineProblem(err) != "" {
			return false, "", err
		}
	}
	return false, "", nil
}
