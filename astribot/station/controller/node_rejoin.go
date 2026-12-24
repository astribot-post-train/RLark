package controller

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// rejoinRequestPrefix marks the request ID of a Join that brings a joined
// robot back under the node and the tunnel identity it already has.
const rejoinRequestPrefix = "rejoin-"

func isRejoin(op *stationv1alpha1.NodeOperation) bool {
	return op.Spec.Action == stationv1alpha1.NodeOperationJoin && strings.HasPrefix(op.Spec.RequestID, rejoinRequestPrefix)
}

var (
	//go:embed scripts/read-public-key.sh
	readPublicKeyScript string
	//go:embed scripts/restore-tunnel.sh
	restoreTunnelScript string
)

// rejoin is the only stage (Preflight) of a rejoin that runs on the machine:
// the machine keeps its node and its WireGuard key, gets back the tunnel
// document it was enrolled with, and is done once it answers as that node.
// Nothing is reset or installed, and no record is written.
func (s machineStage) rejoin(ctx context.Context) (done bool, nodeUID string, err error) {
	if _, _, err := memberNode(ctx, s.Members, s.op, "existing member Node"); err != nil {
		return false, "", fmt.Errorf("%w: %w", ErrRejoinStateUnavailable, err)
	}
	enrollment, err := s.joinedRobot(ctx)
	if err != nil {
		// Not wrapped: a management API that does not answer must not read as the member cluster's.
		return false, "", fmt.Errorf("%w: %v", ErrRejoinStateUnavailable, err)
	}
	node, sudo, _, err := s.dialNode(ctx)
	if err != nil {
		return false, "", err
	}
	defer node.Close()
	localKey, err := RunNodeSudoScript(ctx, node, readPublicKeyScript, sudo)
	if err != nil {
		return false, "", fmt.Errorf("%w: existing WireGuard key is unavailable: %v", ErrRejoinStateUnavailable, err)
	}
	if strings.TrimSpace(string(localKey)) != enrollment.Spec.PublicKey {
		return false, "", fmt.Errorf("%w: local WireGuard identity does not match NodeAdmission", ErrRejoinStateUnavailable)
	}
	if _, err := RunNodeSudoStream(ctx, node, restoreTunnelScript, sudo, strings.NewReader(enrollment.Status.Config)); err != nil {
		return false, "", fmt.Errorf("restore original station tunnel document: %w", err)
	}
	if err := s.waitForExistingIdentity(ctx); err != nil {
		return false, "", err
	}
	return true, s.op.Spec.NodeUID, nil
}

// joinedRobot is the enrollment of the robot the operation's admission let in,
// with the tunnel document it was given: all three are of one identity.
func (s machineStage) joinedRobot(ctx context.Context) (*stationv1alpha1.NetworkEnrollment, error) {
	admission, err := s.admission(ctx)
	if err != nil {
		return nil, err
	}
	spec := admission.Spec
	joined := admission.Status.Phase == stationv1alpha1.NodeAdmissionJoined && spec.PublicKey != ""
	if !joined || !admitsRobot(spec, s.op.Spec.ClusterID, s.class.Name) {
		return nil, errors.New("existing NodeAdmission is not a joined Robot identity")
	}
	enrollment, err := readEnrollment(ctx, s.Reader, s.op.Namespace, s.op.Spec.NodeName)
	if err != nil {
		return nil, err
	}
	// The controller computed the document and station-gateway validates it: its hash is what proves it is unchanged.
	status, digest := enrollment.Status, sha256.Sum256([]byte(enrollment.Status.Config))
	recorded := enrollment.Spec
	sameNode := recorded.ClusterID == s.op.Spec.ClusterID && recorded.NodeUID == s.op.Spec.NodeUID && recorded.PublicKey == spec.PublicKey
	configured := status.Phase == stationv1alpha1.NetworkEnrollmentEnrolled && status.Config != "" && status.ConfigHash == hex.EncodeToString(digest[:])
	if !sameNode || !configured {
		return nil, errors.New("original NetworkEnrollment identity or configuration does not match")
	}
	return enrollment, nil
}

// waitForExistingIdentity waits until the machine, reached again after its
// tunnel restarted, answers as the operation's node.
func (s machineStage) waitForExistingIdentity(ctx context.Context) error {
	deadline := time.NewTimer(45 * time.Second)
	defer deadline.Stop()
	for {
		node, sudo, _, err := s.dialNode(ctx)
		if err == nil {
			output, readErr := RunNodeSudoScript(ctx, node, installObservationScript, sudo)
			_ = node.Close()
			if readErr == nil {
				seen := parseInstallObservation(output)
				if seen.Node != s.op.Spec.NodeName {
					return fmt.Errorf("%w: machine identity reports node %q, expected %q", ErrRejoinStateUnavailable, seen.Node, s.op.Spec.NodeName)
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
