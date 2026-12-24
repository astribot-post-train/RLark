package controller

import (
	"context"
	"fmt"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// powerOff powers a robot off before it is removed, the robot's own way:
// its wanted power is set to off, as the Gateway's robot-power API sets it,
// and its model Addon stops the driver, waits for the arms to sink and turns
// the motors off. The stage is done when the robot reads off. A robot whose
// node no longer reports is not powered off: the removal says so and goes on.
func (e *NodeLifecycleExecutor) powerOff(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	_, node, err := memberNode(ctx, e.Members, op, "node before power off")
	if err != nil {
		return false, err
	}
	state, robot := node.Labels[stationv1alpha1.RobotPowerStateLabel]
	switch {
	case !robot:
		return true, nil
	case !rlarkv1alpha1.KubernetesNodeReady(node):
		return true, e.notePowerOff(ctx, op, "not powered off: the node no longer reports (power "+state+")")
	case state == "off":
		return true, e.notePowerOff(ctx, op, "powered off")
	}
	wanted, err := orNone(readManagementNode(ctx, e.Management, op.Namespace, op.Spec.NodeName))
	if err != nil {
		return false, fmt.Errorf("read the robot's wanted power: %w", err)
	}
	if wanted == nil {
		return false, fmt.Errorf("the management plane has no Node %s to set the robot's power on", op.Spec.NodeName)
	}
	// One press of its own per removal: a robot wanted off before may have been started at the vendor's page since,
	// and its power service lowers it again only on a new press.
	by := "removal " + op.Name + " (" + op.Spec.RequestedBy + ")"
	if stationv1alpha1.ParseRobotDesiredRecord(wanted.Annotations[stationv1alpha1.RobotPowerSetAnnotation]).By == by {
		return false, nil
	}
	off := stationv1alpha1.NewRobotPowerRequest("off", by, e.Now())
	if err := e.Management.Patch(ctx, wanted, robotPowerPatch(off)); err != nil {
		return false, fmt.Errorf("set the robot's wanted power to off: %w", err)
	}
	return false, e.notePowerOff(ctx, op, "power off asked of the robot (was "+state+")")
}

func robotPowerPatch(request stationv1alpha1.RobotPowerRequest) client.Patch {
	return metadataChange{
		Labels:      map[string]any{stationv1alpha1.RobotPowerLabel: request.Label},
		Annotations: map[string]any{stationv1alpha1.RobotPowerSetAnnotation: request.Record},
	}.patch()
}

// notePowerOff writes on the operation what its PowerOff stage found.
func (e *NodeLifecycleExecutor) notePowerOff(ctx context.Context, op *stationv1alpha1.NodeOperation, text string) error {
	if op.Annotations[stationv1alpha1.PowerOffAnnotation] == text {
		return nil
	}
	noted, found := op.DeepCopy(), metadataChange{Annotations: map[string]any{stationv1alpha1.PowerOffAnnotation: text}}
	if err := e.Management.Patch(ctx, noted, found.patch()); err != nil {
		return fmt.Errorf("record the power off on the operation: %w", err)
	}
	// The stage is recorded on top of the note. The rest of op stays: its Node UID may be the one Preflight found.
	op.Annotations, op.ResourceVersion = noted.Annotations, noted.ResourceVersion
	return nil
}
