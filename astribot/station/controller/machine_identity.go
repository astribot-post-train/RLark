package controller

import (
	"context"
	"fmt"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// robotModelRegistered says whether the RobotModel exists; a Server names none.
func robotModelRegistered(ctx context.Context, reader client.Reader, model string) (bool, error) {
	if model == "" {
		return true, nil
	}
	registered, err := orNone(readRecord(ctx, reader, "RobotModel", "", model, &stationv1alpha1.RobotModel{}))
	return registered != nil, err
}

// machineIdentityCondition compares what a node reported of its type with what its admission declares.
func machineIdentityCondition(
	ctx context.Context, reader client.Reader,
	admission *stationv1alpha1.NodeAdmission, observation *stationv1alpha1.NodeObservation, fresh bool,
) (metav1.Condition, error) {
	verified := func(status metav1.ConditionStatus, reason, message string) (metav1.Condition, error) {
		return nodeCondition("IdentityVerified", status, reason, message), nil
	}
	if !fresh {
		return verified(metav1.ConditionUnknown, "ObservationStale", "identity report is outside the authenticated observation freshness window")
	}
	got := observation.Identity
	if got == nil {
		return verified(metav1.ConditionUnknown, "NotReported", "the authenticated node has not reported its machine type")
	}
	if admission == nil || admission.Spec.Machine == nil {
		return verified(metav1.ConditionUnknown, "DesiredUnknown", "the admission declares no machine identity")
	}
	want := admission.Spec.Machine
	if want.Category == stationv1alpha1.MachineCategoryRobot {
		if registered, err := robotModelRegistered(ctx, reader, want.Model); err != nil {
			return metav1.Condition{}, err
		} else if !registered {
			return verified(metav1.ConditionFalse, "UnknownModel", "the selected machine identity is incomplete or references an unknown RobotModel")
		}
	}
	if otherModel := want.Model != "" && got.Model != want.Model; otherModel || got.Category != string(want.Category) {
		return verified(metav1.ConditionFalse, "Mismatch", fmt.Sprintf(
			"selected identity is %s/%s; authenticated Node reports %s/%s", want.Category, want.Model, got.Category, got.Model))
	}
	return verified(metav1.ConditionTrue, "Matched", "authenticated Node identity matches the selected machine identity")
}

// observeMachineIdentity copies onto the Machine what its node reported of its type and how that compared.
func (r *MachineReconciler) observeMachineIdentity(ctx context.Context, machine *stationv1alpha1.Machine) error {
	status := &machine.Status
	if status.ClusterID == "" || status.NodeName == "" {
		return nil
	}
	namespace, err := r.Clusters.Namespace(ctx, status.ClusterID)
	if err != nil {
		return fmt.Errorf("resolve cluster %s for identity observation: %w", status.ClusterID, err)
	}
	enrollment, err := orNone(readEnrollment(ctx, r.Reader, namespace, status.NodeName))
	if err != nil {
		return err // what the Machine says stays
	}
	status.ObservedIdentity = nil
	status.IdentityVerified, status.IdentityReason = "Unknown", "NotReported"
	if enrollment == nil {
		return nil
	}
	observation := enrollment.Status.Observation
	if observation != nil && observation.NodeUID == enrollment.Spec.NodeUID && observation.Identity != nil {
		status.ObservedIdentity = observation.Identity
	}
	if node := enrollment.Status.Node; node != nil {
		if verified := apimeta.FindStatusCondition(node.Conditions, "IdentityVerified"); verified != nil {
			status.IdentityVerified, status.IdentityReason = string(verified.Status), verified.Reason
		}
	}
	return nil
}
