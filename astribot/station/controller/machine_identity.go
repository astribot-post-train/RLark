package controller

import (
	"context"
	"fmt"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// effectiveNodeClassIdentity is a class's kind and model. A class without
// spec.kind/model is identified by its rlark.io/robot-model and
// rlark.io/node-category labels.
func effectiveNodeClassIdentity(class *stationv1alpha1.NodeClass) (kind, model string) {
	kind, model = string(class.Spec.Kind), class.Spec.Model
	if model == "" {
		model = class.Spec.Labels[robotModelKey]
	}
	if kind == "" && (model != "" || class.Spec.Labels[nodeCategoryKey] == "robot") {
		kind = string(stationv1alpha1.MachineCategoryRobot)
	}
	return kind, model
}

// robotModelRegistered says whether a RobotModel named explicitly exists; a class identified by its labels names none.
func robotModelRegistered(ctx context.Context, reader client.Reader, model string) (bool, error) {
	if model == "" {
		return true, nil
	}
	err := reader.Get(ctx, types.NamespacedName{Name: model}, &stationv1alpha1.RobotModel{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// machineIdentityCondition compares what a node reported of its type with what its admission declares.
func machineIdentityCondition(
	ctx context.Context, reader client.Reader, admission *stationv1alpha1.NodeAdmission, observation *stationv1alpha1.NodeObservation, fresh bool,
) (metav1.Condition, error) {
	verified := func(status metav1.ConditionStatus, reason, message string) (metav1.Condition, error) {
		return metav1.Condition{Type: "IdentityVerified", Status: status, Reason: reason, Message: message}, nil
	}
	if !fresh {
		return verified(metav1.ConditionUnknown, "ObservationStale", "identity report is outside the authenticated observation freshness window")
	}
	got := observation.Identity
	if got == nil || got.Category == "" {
		return verified(metav1.ConditionUnknown, "NotReported", "the authenticated node has not reported its machine type")
	}
	want, err := declaredMachineIdentity(ctx, reader, admission)
	if err != nil {
		return metav1.Condition{}, err
	}
	otherModel := want.model != "" && got.Model != want.model
	switch {
	case want.problem != "":
		return verified(metav1.ConditionFalse, want.problem, "the selected machine identity is incomplete or references an unknown RobotModel")
	case want.kind == "":
		return verified(metav1.ConditionUnknown, "DesiredUnknown", "this legacy admission has no unambiguous desired machine identity")
	case got.Category != want.kind || otherModel:
		return verified(metav1.ConditionFalse, "Mismatch", fmt.Sprintf(
			"selected identity is %s/%s; authenticated Node reports %s/%s", want.kind, want.model, got.Category, got.Model))
	}
	return verified(metav1.ConditionTrue, "Matched", "authenticated Node identity matches the selected machine identity")
}

// declaredIdentity is what an admission says its machine is. The problem is why what it names cannot be told; without
// one, an empty kind means that it says nothing.
type declaredIdentity struct{ kind, model, problem string }

// declaredMachineIdentity reads an admission's own spec.machine, else its class, else its labels.
func declaredMachineIdentity(ctx context.Context, reader client.Reader, admission *stationv1alpha1.NodeAdmission) (declaredIdentity, error) {
	if admission == nil {
		return declaredIdentity{}, nil
	}
	if selected := admission.Spec.Machine; selected != nil {
		identity := declaredIdentity{kind: string(selected.Category), model: selected.Model}
		if selected.Category != stationv1alpha1.MachineCategoryRobot {
			return identity, nil
		}
		return checkedIdentity(ctx, reader, identity, selected.Model)
	}
	if admission.Spec.NodeClass != "" {
		class := &stationv1alpha1.NodeClass{}
		if err := reader.Get(ctx, types.NamespacedName{Name: admission.Spec.NodeClass}, class); apierrors.IsNotFound(err) {
			return declaredIdentity{problem: "DesiredUnknown"}, nil
		} else if err != nil {
			return declaredIdentity{}, err
		}
		if kind, model := effectiveNodeClassIdentity(class); model != "" {
			return checkedIdentity(ctx, reader, declaredIdentity{kind: kind, model: model}, class.Spec.Model)
		}
	}
	return labelledIdentity(admission.Spec.Labels), nil
}

// checkedIdentity is an identity whose RobotModel, where one is named, has to be registered.
func checkedIdentity(ctx context.Context, reader client.Reader, identity declaredIdentity, named string) (declaredIdentity, error) {
	registered, err := robotModelRegistered(ctx, reader, named)
	if err != nil {
		return declaredIdentity{}, err
	}
	if !registered {
		identity.problem = "UnknownModel"
	}
	return identity, nil
}

// labelledIdentity identifies an admission with neither spec.machine nor a class that names a model (a server joined by hand).
func labelledIdentity(labels map[string]string) declaredIdentity {
	model, category := labels[robotModelKey], labels[nodeCategoryKey]
	switch {
	case model != "" || category == "robot":
		return declaredIdentity{kind: string(stationv1alpha1.MachineCategoryRobot), model: model}
	case labels["station.rlark.io/machine-type"] == "server" || category != "":
		return declaredIdentity{kind: string(stationv1alpha1.MachineCategoryServer), model: labels["station.rlark.io/machine-model"]}
	}
	return declaredIdentity{}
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
	enrollment, err := readEnrollment(ctx, r.Reader, namespace, status.NodeName)
	unrecorded := apierrors.IsNotFound(err)
	if err != nil && !unrecorded {
		return err // what the Machine says stays
	}
	status.ObservedIdentity = nil
	status.IdentityVerified, status.IdentityReason = "Unknown", "NotReported"
	if unrecorded {
		return nil
	}
	observation := enrollment.Status.Observation
	if observation != nil && observation.NodeUID == enrollment.Spec.NodeUID && observation.Identity != nil {
		identity := observation.Identity
		status.ObservedIdentity = &stationv1alpha1.MachineIdentity{Category: identity.Category, Model: identity.Model, Source: identity.Source,
			ReportedAt: identity.ReportedAt.DeepCopy()}
	}
	if node := enrollment.Status.Node; node != nil {
		if verified := apimeta.FindStatusCondition(node.Conditions, "IdentityVerified"); verified != nil {
			status.IdentityVerified, status.IdentityReason = string(verified.Status), verified.Reason
		}
	}
	return nil
}
