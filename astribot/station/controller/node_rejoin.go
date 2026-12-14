package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"k8s.io/apimachinery/pkg/types"
)

// rejoinRequestPrefix marks the request ID of a Join that brings a joined
// robot back under the node and the tunnel identity it already has.
const rejoinRequestPrefix = "rejoin-"

func isRejoin(op *stationv1alpha1.NodeOperation) bool {
	return op.Spec.Action == "Join" && strings.HasPrefix(op.Spec.RequestID, rejoinRequestPrefix)
}

// restoreTunnelScript puts the tunnel document the node was enrolled with
// (on stdin) back on the machine; the tunnel restarts only when it changed.
const restoreTunnelScript = `set -eu
install -d -m 0755 /run/station-network
cat > /run/station-network/config.json.new
if cmp -s /run/station-network/config.json.new /run/station-network/config.json; then
  rm -f /run/station-network/config.json.new
else
  mv /run/station-network/config.json.new /run/station-network/config.json
  systemctl restart rlark-station-gateway
fi
`

// rejoin is the only stage (Preflight) of a rejoin that runs on the machine:
// the machine keeps its node and its WireGuard key, gets back the tunnel
// document it was enrolled with, and is done once it answers as that node.
// Nothing is reset or installed, and no record is written.
func (d *InstallerJoinDriver) rejoin(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	if _, _, err := memberNode(ctx, d.Members, op, "existing member Node"); err != nil {
		return false, "", fmt.Errorf("%w: %w", ErrRejoinStateUnavailable, err)
	}
	admission := &stationv1alpha1.NodeAdmission{}
	if err := d.Reader.Get(ctx, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, admission); err != nil {
		return false, "", fmt.Errorf("%w: read existing NodeAdmission: %v", ErrRejoinStateUnavailable, err)
	}
	spec := admission.Spec
	if spec.ClusterID != op.Spec.ClusterID || spec.Serial == "" || spec.NodeClass != class.Name || spec.PublicKey == "" ||
		spec.Machine == nil || spec.Machine.Category != stationv1alpha1.MachineCategoryRobot || admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined {
		return false, "", fmt.Errorf("%w: existing NodeAdmission is not a joined Robot identity", ErrRejoinStateUnavailable)
	}
	enrollment := &stationv1alpha1.NetworkEnrollment{}
	if err := d.Reader.Get(ctx, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.NodeName}, enrollment); err != nil {
		return false, "", fmt.Errorf("%w: read original NetworkEnrollment: %v", ErrRejoinStateUnavailable, err)
	}
	// The controller computed the document and station-gateway validates it: its hash is what proves it is unchanged.
	digest := sha256.Sum256([]byte(enrollment.Status.Config))
	if enrollment.Spec.ClusterID != op.Spec.ClusterID || enrollment.Spec.NodeUID != op.Spec.NodeUID || enrollment.Spec.PublicKey != spec.PublicKey ||
		enrollment.Status.Phase != stationv1alpha1.NetworkEnrollmentEnrolled || enrollment.Status.Config == "" || enrollment.Status.ConfigHash != hex.EncodeToString(digest[:]) {
		return false, "", fmt.Errorf("%w: original NetworkEnrollment identity or configuration does not match", ErrRejoinStateUnavailable)
	}
	node, sudo, _, err := dialNode(ctx, class, accounts, at)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	localKey, err := RunNodeSudoScript(ctx, node, "test -s /var/lib/station/wg/private.key && /opt/rlark/bin/station-gateway --key /var/lib/station/wg/private.key --public-key", sudo)
	if err != nil {
		return false, "", fmt.Errorf("%w: existing WireGuard key is unavailable: %v", ErrRejoinStateUnavailable, err)
	}
	if strings.TrimSpace(string(localKey)) != spec.PublicKey {
		return false, "", fmt.Errorf("%w: local WireGuard identity does not match NodeAdmission", ErrRejoinStateUnavailable)
	}
	if _, err := RunNodeSudoStream(ctx, node, restoreTunnelScript, sudo, strings.NewReader(enrollment.Status.Config)); err != nil {
		return false, "", fmt.Errorf("restore original station tunnel document: %w", err)
	}
	if err := d.waitForExistingIdentity(ctx, op, class, accounts, at); err != nil {
		return false, "", err
	}
	return true, op.Spec.NodeUID, nil
}

func (d *InstallerJoinDriver) waitForExistingIdentity(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) error {
	deadline := time.NewTimer(45 * time.Second)
	defer deadline.Stop()
	for {
		node, sudo, _, err := dialNode(ctx, class, accounts, at)
		if err == nil {
			output, readErr := RunNodeSudoScript(ctx, node, installObservationScript, sudo)
			_ = node.Close()
			if readErr == nil {
				seen := parseInstallObservation(output)
				if seen.Node != op.Spec.NodeName {
					return fmt.Errorf("%w: machine identity reports node %q, expected %q", ErrRejoinStateUnavailable, seen.Node, op.Spec.NodeName)
				}
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("%w: restored tunnel did not make the existing node reachable within 45 seconds", ErrRejoinStateUnavailable)
		case <-time.After(time.Second):
		}
	}
}
