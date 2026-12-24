package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// RobotPowerOff powers a robot off before it is removed, the robot's own way:
// its wanted power is set to off, as the Gateway's robot-power API sets it,
// and its model Addon stops the driver, waits for the arms to sink and turns
// the motors off. The stage is done when the robot reads off. A robot whose
// node no longer reports is not powered off: the removal says so and goes on.
type RobotPowerOff struct {
	Members NodeMemberClientSource
	// Management reads and writes the management plane's Node and the operation.
	Management client.Client
	Now        func() time.Time
}

func (p RobotPowerOff) PowerOff(ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, error) {
	_, node, err := memberNode(ctx, p.Members, op, "node before power off")
	if err != nil {
		return false, err
	}
	state, robot := node.Labels[stationv1alpha1.RobotPowerStateLabel]
	switch {
	case !robot:
		return true, nil
	case !nodeReady(node):
		return true, p.note(ctx, op, "not powered off: the node no longer reports (power "+state+")")
	case state == "off":
		return true, p.note(ctx, op, "powered off")
	}
	wanted := managementNode(op.Namespace, op.Spec.NodeName)
	if err := p.Management.Get(ctx, client.ObjectKeyFromObject(wanted), wanted); err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("read the robot's wanted power: %w", err)
	} else if err != nil {
		return false, fmt.Errorf("the management plane has no Node %s to set the robot's power on", op.Spec.NodeName)
	}
	// One press of its own per removal: a robot wanted off before may have been started at the vendor's page since,
	// and its power service lowers it again only on a new press.
	if strings.Contains(wanted.GetAnnotations()[stationv1alpha1.RobotPowerSetAnnotation], `"by":"removal `+op.Name+` (`) {
		return false, nil
	}
	_, off := robotPowerRequest("off", "removal "+op.Name+" ("+op.Spec.RequestedBy+")", p.Now().UTC())
	if err := p.Management.Patch(ctx, wanted, off); err != nil {
		return false, fmt.Errorf("set the robot's wanted power to off: %w", err)
	}
	return false, p.note(ctx, op, "power off asked of the robot (was "+state+")")
}

// robotPowerRequest is a press of a robot's power for its management Node, as the Gateway's robot-power API writes it:
// the power wanted with the time of the press, and who set it.
func robotPowerRequest(desired, by string, at time.Time) (power string, patch client.Patch) {
	power = fmt.Sprintf("%s.%d", desired, at.UnixMilli())
	record, _ := json.Marshal(map[string]string{"desired": desired, "by": by, "at": at.Format(time.RFC3339)})
	data, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"labels":      map[string]string{stationv1alpha1.RobotPowerLabel: power},
		"annotations": map[string]string{stationv1alpha1.RobotPowerSetAnnotation: string(record)},
	}})
	return power, client.RawPatch(types.MergePatchType, data)
}

// note writes on the operation what its PowerOff stage found.
func (p RobotPowerOff) note(ctx context.Context, op *stationv1alpha1.NodeOperation, text string) error {
	if op.Annotations[stationv1alpha1.PowerOffAnnotation] == text {
		return nil
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{stationv1alpha1.PowerOffAnnotation: text}}})
	noted := op.DeepCopy()
	if err := p.Management.Patch(ctx, noted, client.RawPatch(types.MergePatchType, patch)); err != nil {
		return fmt.Errorf("record the power off on the operation: %w", err)
	}
	// The stage is recorded on top of the note. The rest of op stays: its Node UID may be the one Preflight found.
	op.Annotations, op.ResourceVersion = noted.Annotations, noted.ResourceVersion
	return nil
}
