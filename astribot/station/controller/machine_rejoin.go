package controller

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// rejoin brings a joined robot back under the node and the tunnel identity it
// has, through its existing NodeAdmission and the class's accounts.
func (r *MachineReconciler) rejoin(ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, node machineNode) error {
	status, requestID := &machine.Status, machine.Spec.RejoinRequestID
	retried, err := r.rejoinStopped(ctx, status, node.namespace)
	if err != nil {
		return err
	}
	refuse := func(why string) error {
		status.Problem, status.Message = stationv1alpha1.MachineJoinBlocked, why
		return nil
	}
	isNode := status.NodeName != "" && status.ClusterID != ""
	joined := status.Phase == stationv1alpha1.MachineJoined || retried
	switch {
	case !isNode || !joined:
		return refuse("machine is not an existing joined node")
	case node.admission == nil:
		return refuse("the existing NodeAdmission is missing")
	case !admissionOfRobot(node.admission.Spec, status, class.Name):
		return refuse("the existing NodeAdmission identity does not match this Robot Machine")
	}
	// The rejoin is of the Node instance the robot's record names: the install
	// check refuses a member Node of another UID.
	enrollment, err := readEnrollment(ctx, r.Reader, node.namespace, status.NodeName)
	if apierrors.IsNotFound(err) {
		return refuse("the existing node's record names no Node UID")
	} else if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(status.NodeName + "\x00" + requestID))
	status.Entry.HostKeyFingerprint = entryLoginKey(machine, node.ownKey)
	// It names no holder: the robot keeps the one it has.
	if err := r.startJoinRequest(ctx, machine, class, node.namespace, joinRequest{
		id:        rejoinRequestPrefix + requestID,
		operation: "join-" + rejoinRequestPrefix + hex.EncodeToString(digest[:8]),
		by:        cmp.Or(machine.Spec.RejoinRequestedBy, "station-controller"),
		nodeUID:   enrollment.Spec.NodeUID,
	}); err != nil {
		return err
	}
	status.RejoinRequestID = requestID
	return nil
}

// rejoinStopped says whether the machine's last rejoin ended without the node: it can be asked for again.
func (r *MachineReconciler) rejoinStopped(ctx context.Context, status *stationv1alpha1.MachineStatus, namespace string) (bool, error) {
	if status.Phase != stationv1alpha1.MachineAdmitted || status.RejoinRequestID == "" || status.Operation == "" {
		return false, nil
	}
	previous, err := readOperation(ctx, r.Reader, namespace, status.Operation)
	if err != nil {
		return false, err
	}
	phase := previous.Status.Phase
	return phase == stationv1alpha1.NodeOperationFailed || phase == stationv1alpha1.NodeOperationBlocked, nil
}

// admissionOfRobot says whether an admission is of the robot itself: its cluster, its serial, its class.
func admissionOfRobot(spec stationv1alpha1.NodeAdmissionSpec, status *stationv1alpha1.MachineStatus, class string) bool {
	robot := spec.Machine != nil && spec.Machine.Category == stationv1alpha1.MachineCategoryRobot
	sameSerial := spec.Serial != "" && spec.Serial == status.Serial
	return robot && sameSerial && spec.ClusterID == status.ClusterID && spec.NodeClass == class
}
