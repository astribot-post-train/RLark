package gateway

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

type machineRejoinRequest struct {
	ClusterID  string `json:"cluster_id"`
	RequestID  string `json:"request_id"`
	RobotModel string `json:"robot_model,omitempty"`
}

func (r machineRejoinRequest) valid() bool {
	return len(validation.IsDNS1123Subdomain(r.ClusterID)) == 0 &&
		len(validation.IsDNS1123Subdomain(r.RequestID)) == 0 && len(r.RequestID) <= 120 &&
		(r.RobotModel == "" || len(validation.IsDNS1123Label(r.RobotModel)) == 0)
}

// machineRejoin is a rejoin request with the robot's Machine and what it says of the join; namespace is the cluster's.
type machineRejoin struct {
	machineRejoinRequest
	namespace, nodeName, serial, className string
	machine                                stationv1alpha1.Machine
}

func newMachineRejoin(request machineRejoinRequest, namespace string, machine stationv1alpha1.Machine) machineRejoin {
	// A Machine admitted without choosing a class keeps the class discovery saw on it in spec.nodeClass (the CRD's
	// rule: an empty spec.admit.nodeClass uses spec.nodeClass).
	className := cmp.Or(ptr.Deref(machine.Spec.Admit, stationv1alpha1.MachineAdmit{}).NodeClass, machine.Spec.NodeClass)
	return machineRejoin{
		machineRejoinRequest: request, namespace: namespace,
		nodeName: machine.Status.NodeName, serial: machine.Status.Serial, className: className, machine: machine,
	}
}

// handleRejoinMachine answers POST /api/v1/station/machines/:name/rejoin: a one-shot retry of a joined robot's join,
// under its existing NodeAdmission and as its registered model. Asking again with the same request_id answers the
// same operation.
func (g *Gateway) handleRejoinMachine(c *gin.Context) {
	var request machineRejoinRequest
	if !decodeOneJSON(c, maxNodeOperationRequestBytes, &request, false) {
		return
	}
	if !request.valid() {
		respondError(c, http.StatusBadRequest, "INVALID_REJOIN_REQUEST", "cluster_id, request_id, and robot_model must be valid registered identifiers")
		return
	}
	namespace, err := g.stationNamespace(c, request.ClusterID)
	if err != nil {
		return
	}
	ctx := c.Request.Context()
	machine, err := getTyped[stationv1alpha1.Machine](ctx, g.machines(), c.Param("name"))
	if err != nil {
		respondMachineLookupError(c, err)
		return
	}
	rejoin, refused := g.requestRejoin(ctx, request, namespace, &machine, c.GetString(authSubjectKey))
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	g.respondRejoinPending(c, rejoin)
}

// requestRejoin writes the request on the robot's Machine once it may rejoin. A request that is there already is left
// as it is.
func (g *Gateway) requestRejoin(ctx context.Context, request machineRejoinRequest, namespace string, machine *stationv1alpha1.Machine, actor string) (machineRejoin, *refusal) {
	var rejoin machineRejoin
	latest, refused, err := g.changeMachineSpec(ctx, machine, func(machine *stationv1alpha1.Machine) (map[string]any, *refusal) {
		rejoin = newMachineRejoin(request, namespace, *machine)
		if machine.Status.ClusterID != rejoin.ClusterID || rejoin.nodeName == "" || rejoin.serial == "" {
			return nil, errMachineNotJoined
		}
		if machine.Spec.RejoinRequestID == rejoin.RequestID {
			return nil, nil
		}
		if refused := g.rejoinRetryable(ctx, rejoin); refused != nil {
			return nil, refused
		}
		rejoin.machine.Spec.RejoinRequestedBy = actor
		return map[string]any{"rejoinRequestID": rejoin.RequestID, "rejoinRequestedBy": actor}, g.rejoinIdentityMatches(ctx, rejoin)
	})
	if refused != nil || err == nil {
		return rejoin, refused
	}
	// A retry of the same request that raced this one has set it already.
	if latest.Spec.RejoinRequestID == rejoin.RequestID {
		rejoin.machine = *latest
		return rejoin, nil
	}
	return rejoin, refuse(http.StatusConflict, "REJOIN_REQUEST_CONFLICT", "machine changed while the rejoin was being requested")
}

var (
	errMachineNotJoined    = refuse(http.StatusConflict, "MACHINE_NOT_JOINED", "machine is not joined to the requested cluster")
	errNodeOperationLookup = refuse(http.StatusBadGateway, "NODE_OPERATION_LOOKUP_FAILED", "node operation lookup failed")
)

// rejoinRetryable refuses while another rejoin is under way, and a machine neither joined nor admitted after a join
// that failed.
func (g *Gateway) rejoinRetryable(ctx context.Context, rejoin machineRejoin) *refusal {
	status, rejoinID := rejoin.machine.Status, rejoin.machine.Spec.RejoinRequestID
	joined := status.Phase == stationv1alpha1.MachineJoined
	if rejoinID == "" {
		if !joined {
			return errMachineNotJoined
		}
		return nil
	}
	previous, refused := g.previousRejoin(ctx, rejoin)
	switch {
	case refused != nil:
		return refused
	case status.RejoinRequestID != rejoinID || previous == rejoinRunning:
		return refuse(http.StatusConflict, "REJOIN_IN_PROGRESS", "another rejoin request is active")
	case joined || status.Phase == stationv1alpha1.MachineAdmitted && previous == rejoinStopped:
		return nil
	}
	return refuse(http.StatusConflict, "MACHINE_NOT_JOINED", "machine is not in a retryable joined state")
}

type rejoinState int

const (
	rejoinWithdrawn rejoinState = iota
	rejoinRunning
	rejoinSucceeded
	rejoinStopped
)

// previousRejoin is how the operation the Machine names went. A rejoin that was withdrawn leaves no operation, or the
// name of one that is gone.
func (g *Gateway) previousRejoin(ctx context.Context, rejoin machineRejoin) (rejoinState, *refusal) {
	name := rejoin.machine.Status.Operation
	if name == "" {
		return rejoinWithdrawn, nil
	}
	operation, err := getTyped[stationv1alpha1.NodeOperation](ctx, g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(rejoin.namespace), name)
	switch {
	case apierrors.IsNotFound(err):
		return rejoinWithdrawn, nil
	case err != nil:
		return rejoinRunning, errNodeOperationLookup
	case !nodeOperationEnded(operation.Status.Phase):
		return rejoinRunning, nil
	case operation.Status.Phase == "Succeeded":
		return rejoinSucceeded, nil
	}
	return rejoinStopped, nil
}

func nodeOperationEnded(phase string) bool {
	return phase == "Succeeded" || phase == "Failed" || phase == "Blocked"
}

// rejoinIdentityMatches checks the robot against its NodeAdmission, its Robot NodeClass and a registered model it is
// observed as, and that no Join of the node is under way.
func (g *Gateway) rejoinIdentityMatches(ctx context.Context, rejoin machineRejoin) *refusal {
	admission, refused := g.rejoinAdmission(ctx, rejoin)
	if refused != nil {
		return refused
	}
	class, err := getTyped[stationv1alpha1.NodeClass](ctx, g.stationClient.Resource(stationidentity.NodeClassGVR), rejoin.className)
	if err != nil {
		return refuse(http.StatusConflict, "ROBOT_NODE_CLASS_REQUIRED", "the existing Robot NodeClass is unavailable")
	}
	_, classModel := class.Identity()
	if class.Spec.Kind != stationv1alpha1.MachineCategoryRobot && classModel == "" {
		return refuse(http.StatusConflict, "ROBOT_NODE_CLASS_REQUIRED", "the existing NodeClass is not a Robot class")
	}
	// A NodeAdmission made from a NodeClass without spec.model has no machine model: the Machine's admission names it.
	admittedModel := cmp.Or(admission.Spec.Machine.Model, ptr.Deref(rejoin.machine.Spec.Admit, stationv1alpha1.MachineAdmit{}).Model)
	if refused := rejoinModelRefusal(admittedModel, rejoin.RobotModel, classModel); refused != nil {
		return refused
	}
	if _, err := g.stationClient.Resource(stations.RobotModelsResource).Get(ctx, classModel, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return refuse(http.StatusBadRequest, "UNKNOWN_ROBOT_MODEL", "robot_model is not registered")
	} else if err != nil {
		return refuse(http.StatusBadGateway, "ROBOT_MODEL_LOOKUP_FAILED", "RobotModel lookup failed")
	}
	if !observedAsRobot(rejoin.machine.Status, classModel) {
		return refuse(http.StatusConflict, "ROBOT_IDENTITY_MISMATCH", "observed Robot identity does not match the registered model")
	}
	if access := class.Spec.Access; access == nil || access.Entry == (stationv1alpha1.NodeClassEntry{}) || access.Node == (stationv1alpha1.NodeClassHost{}) {
		return refuse(http.StatusConflict, "NODE_CLASS_CREDENTIALS_UNAVAILABLE", "NodeClass access configuration is incomplete")
	}
	return g.noActiveJoin(ctx, rejoin)
}

// rejoinAdmission is the NodeAdmission the robot joined under.
func (g *Gateway) rejoinAdmission(ctx context.Context, rejoin machineRejoin) (stationv1alpha1.NodeAdmission, *refusal) {
	admission, err := getTyped[stationv1alpha1.NodeAdmission](ctx, g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(rejoin.namespace), rejoin.nodeName)
	if apierrors.IsNotFound(err) {
		return admission, refuse(http.StatusConflict, "NODE_ADMISSION_NOT_FOUND", "the existing NodeAdmission is missing")
	}
	if err != nil {
		return admission, refuse(http.StatusBadGateway, "NODE_ADMISSION_LOOKUP_FAILED", "NodeAdmission lookup failed")
	}
	if admission.Spec.ClusterID != rejoin.ClusterID || admission.Spec.Serial != rejoin.serial ||
		admission.Spec.Machine == nil || admission.Spec.Machine.Category != stationv1alpha1.MachineCategoryRobot ||
		admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined {
		return admission, refuse(http.StatusConflict, "NODE_IDENTITY_MISMATCH", "NodeAdmission identity does not match the Robot Machine")
	}
	return admission, nil
}

// observedAsRobot is false for a machine seen as anything but a robot of the model. What was not observed is no
// mismatch.
func observedAsRobot(status stationv1alpha1.MachineStatus, model string) bool {
	observed := ptr.Deref(status.ObservedIdentity, stationv1alpha1.MachineIdentity{})
	return (observed.Model == "" || observed.Model == model) &&
		(observed.Category == "" || observed.Category == "Robot") && status.IdentityVerified != "False"
}

func (g *Gateway) noActiveJoin(ctx context.Context, rejoin machineRejoin) *refusal {
	operations, err := listTyped[stationv1alpha1.NodeOperation](ctx, g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(rejoin.namespace), metav1.ListOptions{})
	if err != nil {
		return errNodeOperationLookup
	}
	for i := range operations {
		op := &operations[i]
		if op.Spec.Action == "Join" && op.Spec.NodeName == rejoin.nodeName && !nodeOperationEnded(op.Status.Phase) {
			return refuse(http.StatusConflict, "JOIN_IN_PROGRESS", "the node already has an active Join operation")
		}
	}
	return nil
}

// rejoinModelRefusal is why the robot does not rejoin as its class's model, the only one it may be; nil when it does.
func rejoinModelRefusal(admitted, requested, classModel string) *refusal {
	if classModel != "" {
		switch {
		// Naming the class's model also settles a conflict with the one the robot was admitted with.
		case requested == classModel:
			return nil
		case admitted != "" && admitted != classModel:
			return refuse(http.StatusConflict, "ROBOT_MODEL_MISMATCH", "robot_model must resolve the existing model conflict by matching the NodeClass")
		case requested == "":
			return nil
		}
	}
	if requested != "" && admitted != "" && requested != admitted {
		return refuse(http.StatusConflict, "ROBOT_MODEL_MISMATCH", "robot_model does not match the existing node identity")
	}
	return refuse(http.StatusBadRequest, "ROBOT_MODEL_REQUIRED", "a registered RobotModel matching the NodeClass is required")
}

func rejoinOperationName(nodeName, requestID string) string {
	digest := sha256.Sum256([]byte(nodeName + "\x00" + requestID))
	return "join-rejoin-" + hex.EncodeToString(digest[:8])
}

// respondRejoinPending answers 202 with the rejoin's NodeOperation, or what it will be while station-controller has
// not made it yet.
func (g *Gateway) respondRejoinPending(c *gin.Context, rejoin machineRejoin) {
	name := rejoinOperationName(rejoin.nodeName, rejoin.RequestID)
	var data map[string]any
	operation, err := g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(rejoin.namespace).Get(c.Request.Context(), name, metav1.GetOptions{})
	switch {
	case err == nil:
		data = safeNodeOperation(operation)
	case apierrors.IsNotFound(err):
		data = map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeOperation", "metadata": map[string]any{"name": name, "namespace": rejoin.namespace},
			"spec": map[string]any{"requestID": "rejoin-" + rejoin.RequestID, "action": "Join", "nodeName": rejoin.nodeName, "clusterID": rejoin.machine.Status.ClusterID,
				"admission": rejoin.nodeName, "nodeClass": rejoin.className, "requestedBy": rejoin.machine.Spec.RejoinRequestedBy},
			"status": map[string]any{"phase": "Pending"}}
	default:
		respondRefusal(c, errNodeOperationLookup)
		return
	}
	c.Header("Location", "/api/v1/station/node-operations/"+name+"?cluster_id="+rejoin.ClusterID)
	c.JSON(http.StatusAccepted, gin.H{"data": data})
}
