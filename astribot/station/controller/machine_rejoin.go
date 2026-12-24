package controller

import (
	"cmp"
	"context"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// rejoin brings a joined robot back under the node and the tunnel identity it
// has, through its existing NodeAdmission and the class's accounts.
func (p machinePass) rejoin(ctx context.Context) error {
	status, requestID := &p.machine.Status, p.machine.Spec.RejoinRequestID
	retried, err := p.rejoinStopped(ctx)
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
	case p.node.admission == nil:
		return refuse("the existing NodeAdmission is missing")
	case !admitsRobot(p.node.admission.Spec, status, p.class.Name):
		return refuse("the existing NodeAdmission identity does not match this Robot Machine")
	}
	// The rejoin is of the Node instance the robot's record names: the install
	// check refuses a member Node of another UID.
	enrollment, err := readEnrollment(ctx, p.Reader, p.node.namespace, status.NodeName)
	if apierrors.IsNotFound(err) {
		return refuse("the existing node's record names no Node UID")
	} else if err != nil {
		return err
	}
	status.Entry.HostKeyFingerprint = entryLoginKey(p.machine, p.node.ownKey)
	// It names no holder: the robot keeps the one it has.
	if err := p.startJoinRequest(ctx, p.node.namespace, joinRequest{
		id:        stationv1alpha1.RejoinRequestPrefix + requestID,
		operation: stationv1alpha1.RejoinOperationName(status.NodeName, requestID),
		by:        cmp.Or(p.machine.Spec.RejoinRequestedBy, "station-controller"),
		nodeUID:   enrollment.Spec.NodeUID,
	}); err != nil {
		return err
	}
	status.RejoinRequestID = requestID
	return nil
}

// rejoinStopped says whether the machine's last rejoin ended without the node: it can be asked for again.
func (p machinePass) rejoinStopped(ctx context.Context) (bool, error) {
	status := &p.machine.Status
	if status.Phase != stationv1alpha1.MachineAdmitted || status.RejoinRequestID == "" || status.Operation == "" {
		return false, nil
	}
	previous, err := readOperation(ctx, p.Reader, p.node.namespace, status.Operation)
	if err != nil {
		return false, err
	}
	return previous.Status.Phase == stationv1alpha1.NodeOperationBlocked, nil
}

// admitsRobot says whether an admission is of this one robot (it has its serial), in its cluster and with its class.
func admitsRobot(spec stationv1alpha1.NodeAdmissionSpec, status *stationv1alpha1.MachineStatus, class string) bool {
	robot := spec.Machine != nil && spec.Machine.Category == stationv1alpha1.MachineCategoryRobot
	sameMachine := spec.Serial != "" && spec.Serial == status.Serial
	return robot && sameMachine && spec.ClusterID == status.ClusterID && spec.NodeClass == class
}
