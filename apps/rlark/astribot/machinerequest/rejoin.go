package machinerequest

import (
	"cmp"
	"context"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// RejoinRequest is a one-shot retry of a joined robot's join, under its existing NodeAdmission and as its registered
// model.
type RejoinRequest struct {
	ClusterID  string `json:"cluster_id"`
	RequestID  string `json:"request_id"`
	RobotModel string `json:"robot_model,omitempty"`
}

func (r RejoinRequest) valid() bool {
	return len(validation.IsDNS1123Subdomain(r.ClusterID)) == 0 &&
		len(validation.IsDNS1123Subdomain(r.RequestID)) == 0 && len(r.RequestID) <= 120 &&
		(r.RobotModel == "" || len(validation.IsDNS1123Label(r.RobotModel)) == 0)
}

// rejoinClass is the class the robot joins as. A Machine admitted without choosing one keeps the class discovery saw on
// it in spec.nodeClass (the CRD's rule: an empty spec.admit.nodeClass uses spec.nodeClass).
func rejoinClass(machine *stationv1alpha1.Machine) string {
	return cmp.Or(admitOf(machine).NodeClass, machine.Spec.NodeClass)
}

// Rejoin writes the request on the robot's Machine once it may rejoin, and answers the rejoin's NodeOperation. A
// request that is there already is left as it is: asking again answers the same operation.
func (s Service) Rejoin(ctx context.Context, name string, request RejoinRequest, actor string) (*unstructured.Unstructured, *refuse.Refusal) {
	if !request.valid() {
		return nil, refuse.New(http.StatusBadRequest, "INVALID_REJOIN_REQUEST",
			"cluster_id, request_id, and robot_model must be valid registered identifiers")
	}
	namespace, refused := s.AgentNamespace(ctx, request.ClusterID)
	if refused != nil {
		return nil, refused
	}
	found, err := typedobject.Get[stationv1alpha1.Machine](ctx, s.Machines, name)
	if err != nil {
		return nil, machineLookupRefusal(err)
	}
	machine, refused, err := changeSpec(ctx, s.Machines, found, func(machine *stationv1alpha1.Machine) (map[string]any, *refuse.Refusal) {
		return s.rejoinSpec(ctx, namespace, machine, request, actor)
	})
	if refused != nil {
		return nil, refused
	}
	// A retry of the same request that raced this one may have set it already.
	if err != nil && machine.Spec.RejoinRequestID != request.RequestID {
		return nil, refuse.New(http.StatusConflict, "REJOIN_REQUEST_CONFLICT", "machine changed while the rejoin was being requested")
	}
	return s.rejoinOperation(ctx, namespace, &machine)
}

// rejoinSpec is the request on the Machine's spec, nil when it is there already; refused unless the machine may rejoin.
func (s Service) rejoinSpec(
	ctx context.Context, namespace string, machine *stationv1alpha1.Machine, request RejoinRequest, actor string,
) (map[string]any, *refuse.Refusal) {
	if machine.Status.ClusterID != request.ClusterID || machine.Status.NodeName == "" || machine.Status.Serial == "" {
		return nil, errMachineNotJoined
	}
	if machine.Spec.RejoinRequestID == request.RequestID {
		return nil, nil
	}
	if refused := s.rejoinRetryable(ctx, namespace, machine); refused != nil {
		return nil, refused
	}
	class, refused := s.rejoinIdentity(ctx, namespace, machine, request.RobotModel)
	if refused != nil {
		return nil, refused
	}
	if class.Spec.Access == nil {
		return nil, refuse.New(http.StatusConflict, "NODE_CLASS_CREDENTIALS_UNAVAILABLE", "NodeClass access configuration is incomplete")
	}
	joins, err := s.ActiveOperations(ctx, namespace, machine.Status.NodeName, stationv1alpha1.NodeOperationJoin)
	if err != nil {
		return nil, errOperationLookup
	}
	if len(joins) > 0 {
		return nil, refuse.New(http.StatusConflict, "JOIN_IN_PROGRESS", "the node already has an active Join operation")
	}
	return map[string]any{"rejoinRequestID": request.RequestID, "rejoinRequestedBy": actor}, nil
}

// rejoinRetryable refuses while another rejoin is under way, and a machine neither joined nor admitted after a join
// that failed.
func (s Service) rejoinRetryable(ctx context.Context, namespace string, machine *stationv1alpha1.Machine) *refuse.Refusal {
	status, rejoinID := machine.Status, machine.Spec.RejoinRequestID
	joined := status.Phase == stationv1alpha1.MachineJoined
	if rejoinID == "" {
		if !joined {
			return errMachineNotJoined
		}
		return nil
	}
	previous, refused := s.previousRejoin(ctx, namespace, status.Operation)
	running := previous != "" && !stationv1alpha1.NodeOperationEnded(previous)
	switch {
	case refused != nil:
		return refused
	case status.RejoinRequestID != rejoinID || running:
		return refuse.New(http.StatusConflict, "REJOIN_IN_PROGRESS", "another rejoin request is active")
	case joined || status.Phase == stationv1alpha1.MachineAdmitted && stationv1alpha1.NodeOperationStopped(previous):
		return nil
	}
	return refuse.New(http.StatusConflict, "MACHINE_NOT_JOINED", "machine is not in a retryable joined state")
}

// previousRejoin is the phase of the operation the Machine names, "" without one: a rejoin that was withdrawn leaves
// none, or the name of one that is gone.
func (s Service) previousRejoin(ctx context.Context, namespace, name string) (phase string, refused *refuse.Refusal) {
	if name == "" {
		return "", nil
	}
	operation, err := typedobject.Get[stationv1alpha1.NodeOperation](ctx, s.Operations(namespace), name)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", errOperationLookup
	}
	// station-controller has not taken up one without a phase yet.
	return cmp.Or(operation.Status.Phase, "Pending"), nil
}

// rejoinIdentity is the robot's NodeClass, refused unless it, the NodeAdmission, the model the request may name and what
// is observed of the robot agree on one registered model.
func (s Service) rejoinIdentity(
	ctx context.Context, namespace string, machine *stationv1alpha1.Machine, requestedModel string,
) (class stationv1alpha1.NodeClass, refused *refuse.Refusal) {
	admission, refused := s.rejoinAdmission(ctx, namespace, machine)
	if refused != nil {
		return class, refused
	}
	class, refused = s.robotClass(ctx, rejoinClass(machine))
	if refused != nil {
		return class, refused
	}
	model := class.Spec.Model
	if admission.Spec.Machine.Model != model || cmp.Or(requestedModel, model) != model {
		return class, refuse.New(http.StatusConflict, "ROBOT_MODEL_MISMATCH", "robot_model does not match the existing node identity")
	}
	if _, err := s.RobotModels.Get(ctx, model, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return class, refuse.New(http.StatusBadRequest, "UNKNOWN_ROBOT_MODEL", "robot_model is not registered")
	} else if err != nil {
		return class, refuse.New(http.StatusBadGateway, "ROBOT_MODEL_LOOKUP_FAILED", "RobotModel lookup failed")
	}
	if !observedAsRobot(machine.Status, model) {
		return class, refuse.New(http.StatusConflict, "ROBOT_IDENTITY_MISMATCH", "observed Robot identity does not match the registered model")
	}
	return class, nil
}

func (s Service) robotClass(ctx context.Context, name string) (stationv1alpha1.NodeClass, *refuse.Refusal) {
	class, err := typedobject.Get[stationv1alpha1.NodeClass](ctx, s.NodeClasses, name)
	if err != nil {
		return class, refuse.New(http.StatusConflict, "ROBOT_NODE_CLASS_REQUIRED", "the existing Robot NodeClass is unavailable")
	}
	if class.Spec.Kind != stationv1alpha1.MachineCategoryRobot || class.Spec.Model == "" {
		return class, refuse.New(http.StatusConflict, "ROBOT_NODE_CLASS_REQUIRED", "the existing NodeClass is not a Robot class")
	}
	return class, nil
}

// rejoinAdmission is the NodeAdmission the robot joined under.
func (s Service) rejoinAdmission(
	ctx context.Context, namespace string, machine *stationv1alpha1.Machine,
) (stationv1alpha1.NodeAdmission, *refuse.Refusal) {
	admission, err := typedobject.Get[stationv1alpha1.NodeAdmission](ctx, s.Admissions(namespace), machine.Status.NodeName)
	if apierrors.IsNotFound(err) {
		return admission, refuse.New(http.StatusConflict, "NODE_ADMISSION_NOT_FOUND", "the existing NodeAdmission is missing")
	}
	if err != nil {
		return admission, refuse.New(http.StatusBadGateway, "NODE_ADMISSION_LOOKUP_FAILED", "NodeAdmission lookup failed")
	}
	ofMachine := admission.Spec.ClusterID == machine.Status.ClusterID && admission.Spec.Serial == machine.Status.Serial
	ofRobot := admission.Spec.Machine != nil && admission.Spec.Machine.Category == stationv1alpha1.MachineCategoryRobot
	if !ofMachine || !ofRobot || admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined {
		return admission, refuse.New(http.StatusConflict, "NODE_IDENTITY_MISMATCH", "NodeAdmission identity does not match the Robot Machine")
	}
	return admission, nil
}

// observedAsRobot is false for a machine seen as anything but a robot of the model. What was not observed is no
// mismatch.
func observedAsRobot(status stationv1alpha1.MachineStatus, model string) bool {
	observed := ptr.Deref(status.ObservedIdentity, stationv1alpha1.NodeIdentityObservation{})
	return (observed.Model == "" || observed.Model == model) &&
		(observed.Category == "" || observed.Category == "Robot") && status.IdentityVerified != "False"
}

// rejoinOperation is the rejoin's NodeOperation, or what it will be while station-controller has not made it yet.
func (s Service) rejoinOperation(
	ctx context.Context, namespace string, machine *stationv1alpha1.Machine,
) (*unstructured.Unstructured, *refuse.Refusal) {
	status, requestID := machine.Status, machine.Spec.RejoinRequestID
	name := stationv1alpha1.RejoinOperationName(status.NodeName, requestID)
	operation, err := s.Operations(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return operationOf(namespace, name, "Pending", stationv1alpha1.NodeOperationSpec{
			RequestID: stationv1alpha1.RejoinRequestPrefix + requestID, Action: stationv1alpha1.NodeOperationJoin,
			NodeName: status.NodeName, ClusterID: status.ClusterID,
			Admission: status.NodeName, NodeClass: rejoinClass(machine), RequestedBy: machine.Spec.RejoinRequestedBy,
		}), nil
	}
	if err != nil {
		return nil, errOperationLookup
	}
	return operation, nil
}
