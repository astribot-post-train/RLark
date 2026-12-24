package controller

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

var (
	//go:embed scripts/read-public-key.sh
	readPublicKeyScript string
	//go:embed scripts/restore-tunnel.sh
	restoreTunnelScript string
)

// rejoin is what a rejoin does on the machine: it keeps its node and its WireGuard key, gets back the tunnel
// document it was enrolled with, and is done once it answers as that node.
// Nothing is reset or installed, and no record is written.
func (s machineStage) rejoin(ctx context.Context) (done bool, err error) {
	if _, _, err := memberNode(ctx, s.Members, s.op, "existing member Node"); err != nil {
		return false, fmt.Errorf("%w: %w", ErrRejoinStateUnavailable, err)
	}
	// MachineReconciler.rejoin matched the robot and its admission: the record may have changed since.
	enrollment, err := readEnrollment(ctx, s.Reader, s.op.Namespace, s.op.Spec.NodeName)
	if err != nil {
		// Not wrapped: a management API that does not answer must not read as the member cluster's.
		return false, fmt.Errorf("%w: %v", ErrRejoinStateUnavailable, err)
	}
	hasDocument := enrollment.Status.Phase == stationv1alpha1.NetworkEnrollmentEnrolled && enrollment.Status.Config != ""
	if !enrollment.Spec.IsOfNode(s.op.Spec.NodeUID) || !hasDocument {
		return false, fmt.Errorf("%w: original NetworkEnrollment identity or configuration does not match", ErrRejoinStateUnavailable)
	}
	node, sudo, _, err := s.dialNode(ctx)
	if err != nil {
		return false, err
	}
	defer node.Close()
	localKey, err := RunNodeSudoScript(ctx, node, readPublicKeyScript, sudo)
	if err != nil {
		return false, fmt.Errorf("%w: existing WireGuard key is unavailable: %v", ErrRejoinStateUnavailable, err)
	}
	if strings.TrimSpace(string(localKey)) != enrollment.Spec.PublicKey {
		return false, fmt.Errorf("%w: local WireGuard identity does not match NodeAdmission", ErrRejoinStateUnavailable)
	}
	if _, err := RunNodeSudoStream(ctx, node, restoreTunnelScript, sudo, strings.NewReader(enrollment.Status.Config)); err != nil {
		return false, fmt.Errorf("restore original station tunnel document: %w", err)
	}
	if err := s.waitForExistingIdentity(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// waitForExistingIdentity waits until the machine, reached again after its
// tunnel restarted, answers as the operation's node.
func (s machineStage) waitForExistingIdentity(ctx context.Context) error {
	deadline := time.After(45 * time.Second)
	for {
		name, err := s.observedNode(ctx)
		if err == nil && name != s.op.Spec.NodeName {
			return fmt.Errorf("%w: machine identity reports node %q, expected %q", ErrRejoinStateUnavailable, name, s.op.Spec.NodeName)
		}
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("%w: restored tunnel did not make the existing node reachable within 45 seconds", ErrRejoinStateUnavailable)
		case <-time.After(time.Second):
		}
	}
}

// observedNode logs in to the machine and reads which node it is, empty if it is none.
func (s machineStage) observedNode(ctx context.Context) (string, error) {
	node, sudo, _, err := s.dialNode(ctx)
	if err != nil {
		return "", err
	}
	defer node.Close()
	seen, err := observeInstall(ctx, node, sudo, false)
	return seen.Node, err
}
