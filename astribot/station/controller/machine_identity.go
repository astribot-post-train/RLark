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

func machineIdentityCondition(ctx context.Context, reader client.Reader, admission *stationv1alpha1.NodeAdmission, observation *stationv1alpha1.NodeObservation, fresh bool) (metav1.Condition, error) {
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
	wantKind, wantModel, problem, err := desiredMachineIdentity(ctx, reader, admission)
	switch {
	case err != nil:
		return metav1.Condition{}, err
	case problem != "":
		return verified(metav1.ConditionFalse, problem, "the selected machine identity is incomplete or references an unknown RobotModel")
	case wantKind == "":
		return verified(metav1.ConditionUnknown, "DesiredUnknown", "this legacy admission has no unambiguous desired machine identity")
	case got.Category != wantKind || wantModel != "" && got.Model != wantModel:
		return verified(metav1.ConditionFalse, "Mismatch", fmt.Sprintf("selected identity is %s/%s; authenticated Node reports %s/%s", wantKind, wantModel, got.Category, got.Model))
	}
	return verified(metav1.ConditionTrue, "Matched", "authenticated Node identity matches the selected machine identity")
}

// desiredMachineIdentity is what an admission says its machine is: by its own spec.machine, else its class, else its
// labels. The problem is why what it names cannot be told; without one, an empty kind means that it says nothing.
func desiredMachineIdentity(ctx context.Context, reader client.Reader, admission *stationv1alpha1.NodeAdmission) (kind, model, problem string, err error) {
	if admission == nil {
		return "", "", "", nil
	}
	if selected := admission.Spec.Machine; selected != nil {
		kind, model = string(selected.Category), selected.Model
		if selected.Category != stationv1alpha1.MachineCategoryRobot {
			return kind, model, "", nil
		}
		return checkedIdentity(ctx, reader, kind, model, model)
	}
	if admission.Spec.NodeClass != "" {
		class := &stationv1alpha1.NodeClass{}
		if err := reader.Get(ctx, types.NamespacedName{Name: admission.Spec.NodeClass}, class); apierrors.IsNotFound(err) {
			return "", "", "DesiredUnknown", nil
		} else if err != nil {
			return "", "", "", err
		}
		kind, model = effectiveNodeClassIdentity(class)
		if model != "" {
			return checkedIdentity(ctx, reader, kind, model, class.Spec.Model)
		}
	}
	kind, model = labelledIdentity(admission.Spec.Labels)
	return kind, model, "", nil
}

// checkedIdentity is an identity whose RobotModel, where one is named, has to be registered.
func checkedIdentity(ctx context.Context, reader client.Reader, kind, model, named string) (string, string, string, error) {
	registered, err := robotModelRegistered(ctx, reader, named)
	if err != nil {
		return "", "", "", err
	}
	if !registered {
		return kind, model, "UnknownModel", nil
	}
	return kind, model, "", nil
}

// labelledIdentity identifies an admission with neither spec.machine nor a class that names a model (a server joined by hand).
func labelledIdentity(labels map[string]string) (kind, model string) {
	model, category := labels[robotModelKey], labels[nodeCategoryKey]
	switch {
	case model != "" || category == "robot":
		return string(stationv1alpha1.MachineCategoryRobot), model
	case labels["station.rlark.io/machine-type"] == "server" || category != "":
		return string(stationv1alpha1.MachineCategoryServer), labels["station.rlark.io/machine-model"]
	}
	return "", ""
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
	enrollment := &stationv1alpha1.NetworkEnrollment{}
	err = r.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: status.NodeName}, enrollment)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("read NetworkEnrollment %s/%s: %w", namespace, status.NodeName, err)
	}
	status.ObservedIdentity = nil
	status.IdentityVerified, status.IdentityReason = "Unknown", "NotReported"
	if observation := enrollment.Status.Observation; observation != nil && observation.NodeUID == enrollment.Spec.NodeUID && observation.Identity != nil {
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
