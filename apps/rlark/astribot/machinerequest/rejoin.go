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

// rejoin is a request with the robot's Machine and what it says of the join; namespace is the cluster's.
type rejoin struct {
	RejoinRequest
	namespace, className string
	machine              stationv1alpha1.Machine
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
	machine, err := typedobject.Get[stationv1alpha1.Machine](ctx, s.Machines, name)
	if err != nil {
		return nil, machineLookupRefusal(err)
	}
	decided, err := changeSpec(ctx, s.Machines, &machine, func(machine *stationv1alpha1.Machine) decision[rejoin] {
		// A Machine admitted without choosing a class keeps the class discovery saw on it in spec.nodeClass (the CRD's
		// rule: an empty spec.admit.nodeClass uses spec.nodeClass).
		className := cmp.Or(admitOf(machine).NodeClass, machine.Spec.NodeClass)
		return s.judgeRejoin(ctx, rejoin{RejoinRequest: request, namespace: namespace, className: className, machine: *machine}, actor)
	})
	if decided.refused != nil {
		return nil, decided.refused
	}
	if err != nil {
		// A retry of the same request that raced this one has set it already.
		if decided.machine.Spec.RejoinRequestID != request.RequestID {
			return nil, refuse.New(http.StatusConflict, "REJOIN_REQUEST_CONFLICT", "machine changed while the rejoin was being requested")
		}
		decided.found.machine = *decided.machine
	}
	return s.rejoinOperation(ctx, decided.found)
}

// judgeRejoin decides whether the request is written on the Machine it was made of, and by whom it is then asked.
func (s Service) judgeRejoin(ctx context.Context, asked rejoin, actor string) decision[rejoin] {
	status := asked.machine.Status
	if status.ClusterID != asked.ClusterID || status.NodeName == "" || status.Serial == "" {
		return decision[rejoin]{refused: errMachineNotJoined}
	}
	if asked.machine.Spec.RejoinRequestID == asked.RequestID {
		return decision[rejoin]{found: asked}
	}
	refused := s.rejoinRetryable(ctx, asked)
	if refused == nil {
		refused = s.rejoinIdentityMatches(ctx, asked)
	}
	asked.machine.Spec.RejoinRequestedBy = actor
	return decision[rejoin]{
		change:  map[string]any{"rejoinRequestID": asked.RequestID, "rejoinRequestedBy": actor},
		refused: refused, found: asked,
	}
}

// rejoinRetryable refuses while another rejoin is under way, and a machine neither joined nor admitted after a join
// that failed.
func (s Service) rejoinRetryable(ctx context.Context, asked rejoin) *refuse.Refusal {
	status, rejoinID := asked.machine.Status, asked.machine.Spec.RejoinRequestID
	joined := status.Phase == stationv1alpha1.MachineJoined
	if rejoinID == "" {
		if !joined {
			return errMachineNotJoined
		}
		return nil
	}
	previous, refused := s.previousRejoin(ctx, asked)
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
func (s Service) previousRejoin(ctx context.Context, asked rejoin) (phase string, refused *refuse.Refusal) {
	name := asked.machine.Status.Operation
	if name == "" {
		return "", nil
	}
	operation, err := typedobject.Get[stationv1alpha1.NodeOperation](ctx, s.Operations(asked.namespace), name)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", errOperationLookup
	}
	// station-controller has not taken up one without a phase yet.
	return cmp.Or(operation.Status.Phase, "Pending"), nil
}

// rejoinIdentityMatches checks the robot against its NodeAdmission, its Robot NodeClass and a registered model it is
// observed as, and that no Join of the node is under way.
func (s Service) rejoinIdentityMatches(ctx context.Context, asked rejoin) *refuse.Refusal {
	admission, refused := s.rejoinAdmission(ctx, asked)
	if refused != nil {
		return refused
	}
	class, err := typedobject.Get[stationv1alpha1.NodeClass](ctx, s.NodeClasses, asked.className)
	if err != nil {
		return refuse.New(http.StatusConflict, "ROBOT_NODE_CLASS_REQUIRED", "the existing Robot NodeClass is unavailable")
	}
	_, classModel := class.Identity()
	if class.Spec.Kind != stationv1alpha1.MachineCategoryRobot && classModel == "" {
		return refuse.New(http.StatusConflict, "ROBOT_NODE_CLASS_REQUIRED", "the existing NodeClass is not a Robot class")
	}
	// A robot admitted while its class named no model has the one it was given only in its Machine's admission.
	admittedModel := cmp.Or(admission.Spec.Machine.Model, admitOf(&asked.machine).Model)
	if refused := rejoinModelRefusal(admittedModel, asked.RobotModel, classModel); refused != nil {
		return refused
	}
	if _, err := s.RobotModels.Get(ctx, classModel, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return refuse.New(http.StatusBadRequest, "UNKNOWN_ROBOT_MODEL", "robot_model is not registered")
	} else if err != nil {
		return refuse.New(http.StatusBadGateway, "ROBOT_MODEL_LOOKUP_FAILED", "RobotModel lookup failed")
	}
	if !observedAsRobot(asked.machine.Status, classModel) {
		return refuse.New(http.StatusConflict, "ROBOT_IDENTITY_MISMATCH", "observed Robot identity does not match the registered model")
	}
	if class.Spec.Access == nil {
		return refuse.New(http.StatusConflict, "NODE_CLASS_CREDENTIALS_UNAVAILABLE", "NodeClass access configuration is incomplete")
	}
	joins, err := s.ActiveOperations(ctx, asked.namespace, asked.machine.Status.NodeName, "Join")
	if err != nil {
		return errOperationLookup
	}
	if len(joins) > 0 {
		return refuse.New(http.StatusConflict, "JOIN_IN_PROGRESS", "the node already has an active Join operation")
	}
	return nil
}

// rejoinAdmission is the NodeAdmission the robot joined under.
func (s Service) rejoinAdmission(ctx context.Context, asked rejoin) (stationv1alpha1.NodeAdmission, *refuse.Refusal) {
	admission, err := typedobject.Get[stationv1alpha1.NodeAdmission](ctx, s.Admissions(asked.namespace), asked.machine.Status.NodeName)
	if apierrors.IsNotFound(err) {
		return admission, refuse.New(http.StatusConflict, "NODE_ADMISSION_NOT_FOUND", "the existing NodeAdmission is missing")
	}
	if err != nil {
		return admission, refuse.New(http.StatusBadGateway, "NODE_ADMISSION_LOOKUP_FAILED", "NodeAdmission lookup failed")
	}
	ofMachine := admission.Spec.ClusterID == asked.ClusterID && admission.Spec.Serial == asked.machine.Status.Serial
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

// rejoinModelRefusal is why the robot does not rejoin as its class's model, the only one it may be; nil when it does.
func rejoinModelRefusal(admitted, requested, classModel string) *refuse.Refusal {
	required := refuse.New(http.StatusBadRequest, "ROBOT_MODEL_REQUIRED", "a registered RobotModel matching the NodeClass is required")
	switch {
	case classModel == "":
		return required
	// Naming the class's model also settles a conflict with the one the robot was admitted with.
	case requested == classModel:
		return nil
	case admitted != "" && admitted != classModel:
		return refuse.New(http.StatusConflict, "ROBOT_MODEL_MISMATCH",
			"robot_model must resolve the existing model conflict by matching the NodeClass")
	case requested == "":
		return nil
	case admitted == "":
		return required
	}
	return refuse.New(http.StatusConflict, "ROBOT_MODEL_MISMATCH", "robot_model does not match the existing node identity")
}

// rejoinOperation is the rejoin's NodeOperation, or what it will be while station-controller has not made it yet.
func (s Service) rejoinOperation(ctx context.Context, asked rejoin) (*unstructured.Unstructured, *refuse.Refusal) {
	status := asked.machine.Status
	name := stationv1alpha1.RejoinOperationName(status.NodeName, asked.RequestID)
	operation, err := s.Operations(asked.namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": stationv1alpha1.GroupVersion.String(), "kind": "NodeOperation",
			"metadata": map[string]any{"name": name, "namespace": asked.namespace},
			"spec": map[string]any{
				"requestID": stationv1alpha1.RejoinRequestPrefix + asked.RequestID, "action": "Join",
				"nodeName": status.NodeName, "clusterID": status.ClusterID,
				"admission": status.NodeName, "nodeClass": asked.className, "requestedBy": asked.machine.Spec.RejoinRequestedBy,
			},
			"status": map[string]any{"phase": "Pending"},
		}}, nil
	}
	if err != nil {
		return nil, errOperationLookup
	}
	return operation, nil
}
