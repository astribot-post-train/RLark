package controller

import (
	"context"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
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
	switch {
	case status.Phase != stationv1alpha1.MachineJoined && !retried:
		return refuse("machine is not an existing joined node")
	case p.node.admission == nil:
		return refuse("the existing NodeAdmission is missing")
	case !p.node.admission.Spec.IsOfRobot(status.ClusterID, status.Serial) || p.node.admission.Spec.NodeClass != p.class.Name:
		return refuse("the existing NodeAdmission identity does not match this Robot Machine")
	}
	// The rejoin is of the Node instance the robot's record names: the install
	// check refuses a member Node of another UID.
	enrollment, err := orNone(readEnrollment(ctx, p.Reader, p.node.namespace, status.NodeName))
	if err != nil {
		return err
	}
	if enrollment == nil {
		return refuse("the existing node's record names no Node UID")
	}
	status.Entry.HostKeyFingerprint = entryLoginKey(p.machine, p.node.ownKey)
	// It names no holder: the robot keeps the one it has.
	if err := p.startJoinRequest(ctx, p.node.namespace, joinRequest{
		id:        stationv1alpha1.RejoinRequestPrefix + requestID,
		operation: stationv1alpha1.RejoinOperationName(status.NodeName, requestID),
		by:        p.machine.Spec.RejoinRequestedBy,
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
