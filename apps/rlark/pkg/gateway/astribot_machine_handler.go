package gateway

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"net/http"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

type machineRejoinRequest struct {
	ClusterID  string `json:"cluster_id"`
	RequestID  string `json:"request_id"`
	RobotModel string `json:"robot_model,omitempty"`
}

// machineRejoin is a rejoin request with what the handler resolved of the robot's Machine.
type machineRejoin struct {
	machineRejoinRequest
	namespace, nodeName, serial, className string
}

// handleRejoinMachine answers POST /api/v1/station/machines/:name/rejoin: a one-shot retry of a joined robot's join,
// under its existing NodeAdmission and as its registered model. Asking again with the same request_id answers the
// same operation.
func (g *Gateway) handleRejoinMachine(c *gin.Context) {
	var request machineRejoinRequest
	if !decodeOneJSON(c, maxNodeOperationRequestBytes, &request, false) {
		return
	}
	if len(validation.IsDNS1123Subdomain(request.ClusterID)) != 0 || len(validation.IsDNS1123Subdomain(request.RequestID)) != 0 || len(request.RequestID) > 120 || (request.RobotModel != "" && len(validation.IsDNS1123Label(request.RobotModel)) != 0) {
		respondError(c, http.StatusBadRequest, "INVALID_REJOIN_REQUEST", "cluster_id, request_id, and robot_model must be valid registered identifiers")
		return
	}
	ctx := c.Request.Context()
	namespace, err := g.stationNamespace(c, request.ClusterID)
	if err != nil {
		return
	}
	machines := g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace)
	machine, err := getTyped[stationv1alpha1.Machine](ctx, machines, c.Param("name"))
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, "MACHINE_NOT_FOUND", "machine not found")
		return
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, "MACHINE_LOOKUP_FAILED", "machine lookup failed")
		return
	}
	for retried := false; ; retried = true {
		nodeName := machine.Status.NodeName
		serial := machine.Status.Serial
		// A Machine admitted without choosing a class keeps the class discovery saw on it in spec.nodeClass (the CRD's
		// rule: an empty spec.admit.nodeClass uses spec.nodeClass).
		admittedClass := ""
		if machine.Spec.Admit != nil {
			admittedClass = machine.Spec.Admit.NodeClass
		}
		className := cmp.Or(admittedClass, machine.Spec.NodeClass)
		rejoin := machineRejoin{machineRejoinRequest: request, namespace: namespace, nodeName: nodeName, serial: serial, className: className}
		if machine.Status.ClusterID != request.ClusterID || rejoin.nodeName == "" || rejoin.serial == "" {
			respondError(c, http.StatusConflict, "MACHINE_NOT_JOINED", "machine is not joined to the requested cluster")
			return
		}
		if machine.Spec.RejoinRequestID == request.RequestID {
			g.respondRejoinPending(c, &machine, rejoin)
			return
		}
		if !g.rejoinRetryable(c, &machine, namespace) || !g.rejoinIdentityMatches(c, &machine, rejoin) {
			return
		}
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": machine.ResourceVersion}, "spec": map[string]any{"rejoinRequestID": request.RequestID, "rejoinRequestedBy": c.GetString(authSubjectKey)}})
		if _, err := machines.Patch(ctx, machine.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
			latest, readErr := getTyped[stationv1alpha1.Machine](ctx, machines, machine.Name)
			// A retry of the same request that raced this one has set it already.
			if readErr == nil && latest.Spec.RejoinRequestID == request.RequestID {
				g.respondRejoinPending(c, &latest, rejoin)
				return
			}
			// Discovery and the Machine's reconciler write its status all the time: judge the new one once more, unless
			// somebody else asked for something meanwhile.
			if readErr == nil && apierrors.IsConflict(err) && !retried && apiequality.Semantic.DeepEqual(latest.Spec, machine.Spec) {
				machine = latest
				continue
			}
			respondError(c, http.StatusConflict, "REJOIN_REQUEST_CONFLICT", "machine changed while the rejoin was being requested")
			return
		}
		machine.Spec.RejoinRequestID = request.RequestID
		machine.Spec.RejoinRequestedBy = c.GetString(authSubjectKey)
		g.respondRejoinPending(c, &machine, rejoin)
		return
	}
}

// rejoinRetryable refuses while another rejoin is under way, and a machine neither joined nor admitted after a join
// that failed. On refusal it has answered.
func (g *Gateway) rejoinRetryable(c *gin.Context, machine *stationv1alpha1.Machine, namespace string) bool {
	phase, rejoinID := machine.Status.Phase, machine.Spec.RejoinRequestID
	if rejoinID == "" {
		if phase != stationv1alpha1.MachineJoined {
			respondError(c, http.StatusConflict, "MACHINE_NOT_JOINED", "machine is not joined to the requested cluster")
		}
		return phase == stationv1alpha1.MachineJoined
	}
	// A rejoin that was withdrawn leaves no operation, or the name of one that is gone.
	withdrawn, previousPhase := machine.Status.Operation == "", ""
	if !withdrawn {
		previous, err := getTyped[stationv1alpha1.NodeOperation](c.Request.Context(), g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(namespace), machine.Status.Operation)
		withdrawn = apierrors.IsNotFound(err)
		if err != nil && !withdrawn {
			respondError(c, http.StatusBadGateway, "NODE_OPERATION_LOOKUP_FAILED", "node operation lookup failed")
			return false
		}
		previousPhase = previous.Status.Phase
	}
	if machine.Status.RejoinRequestID != rejoinID || !withdrawn && !nodeOperationEnded(previousPhase) {
		respondError(c, http.StatusConflict, "REJOIN_IN_PROGRESS", "another rejoin request is active")
		return false
	}
	if phase != stationv1alpha1.MachineJoined && (phase != stationv1alpha1.MachineAdmitted || withdrawn || previousPhase == "Succeeded") {
		respondError(c, http.StatusConflict, "MACHINE_NOT_JOINED", "machine is not in a retryable joined state")
		return false
	}
	return true
}

func nodeOperationEnded(phase string) bool {
	return phase == "Succeeded" || phase == "Failed" || phase == "Blocked"
}

// rejoinIdentityMatches checks the robot against its NodeAdmission, its Robot NodeClass and a registered model it is
// observed as, and that no Join of the node is under way. On refusal it has answered.
func (g *Gateway) rejoinIdentityMatches(c *gin.Context, machine *stationv1alpha1.Machine, rejoin machineRejoin) bool {
	ctx := c.Request.Context()
	admission, err := getTyped[stationv1alpha1.NodeAdmission](ctx, g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(rejoin.namespace), rejoin.nodeName)
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusConflict, "NODE_ADMISSION_NOT_FOUND", "the existing NodeAdmission is missing")
		return false
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, "NODE_ADMISSION_LOOKUP_FAILED", "NodeAdmission lookup failed")
		return false
	}
	if admission.Spec.ClusterID != rejoin.ClusterID || admission.Spec.Serial != rejoin.serial ||
		admission.Spec.Machine == nil || admission.Spec.Machine.Category != stationv1alpha1.MachineCategoryRobot ||
		admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined {
		respondError(c, http.StatusConflict, "NODE_IDENTITY_MISMATCH", "NodeAdmission identity does not match the Robot Machine")
		return false
	}
	class, err := getTyped[stationv1alpha1.NodeClass](ctx, g.stationClient.Resource(stationidentity.NodeClassGVR), rejoin.className)
	if err != nil {
		respondError(c, http.StatusConflict, "ROBOT_NODE_CLASS_REQUIRED", "the existing Robot NodeClass is unavailable")
		return false
	}
	// NodeClasses made before spec.model name their model only in the robot-model label they give their nodes.
	labelledModel := class.Spec.Labels["rlark.io/robot-model"]
	classModel := cmp.Or(class.Spec.Model, labelledModel)
	if class.Spec.Kind != stationv1alpha1.MachineCategoryRobot && classModel == "" {
		respondError(c, http.StatusConflict, "ROBOT_NODE_CLASS_REQUIRED", "the existing NodeClass is not a Robot class")
		return false
	}
	// A NodeAdmission made from a NodeClass without spec.model has no machine model: the Machine's admission names it.
	admittedModel := admission.Spec.Machine.Model
	machineAdmitModel := ""
	if machine.Spec.Admit != nil {
		machineAdmitModel = machine.Spec.Admit.Model
	}
	original := cmp.Or(admittedModel, machineAdmitModel)
	model, ok := rejoinModel(c, original, rejoin.RobotModel, classModel)
	if !ok {
		return false
	}
	if _, err := g.stationClient.Resource(stations.RobotModelsResource).Get(ctx, model, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		respondError(c, http.StatusBadRequest, "UNKNOWN_ROBOT_MODEL", "robot_model is not registered")
		return false
	} else if err != nil {
		respondError(c, http.StatusBadGateway, "ROBOT_MODEL_LOOKUP_FAILED", "RobotModel lookup failed")
		return false
	}
	observedModel, observedCategory := "", ""
	if obs := machine.Status.ObservedIdentity; obs != nil {
		observedModel, observedCategory = obs.Model, obs.Category
	}
	verified := machine.Status.IdentityVerified
	if (observedModel != "" && observedModel != model) || (observedCategory != "" && observedCategory != "Robot") || verified == "False" {
		respondError(c, http.StatusConflict, "ROBOT_IDENTITY_MISMATCH", "observed Robot identity does not match the registered model")
		return false
	}
	if class.Spec.Access == nil || class.Spec.Access.Entry == (stationv1alpha1.NodeClassEntry{}) || class.Spec.Access.Node == (stationv1alpha1.NodeClassHost{}) {
		respondError(c, http.StatusConflict, "NODE_CLASS_CREDENTIALS_UNAVAILABLE", "NodeClass access configuration is incomplete")
		return false
	}
	operations, err := listTyped[stationv1alpha1.NodeOperation](ctx, g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(rejoin.namespace), metav1.ListOptions{})
	if err != nil {
		respondError(c, http.StatusBadGateway, "NODE_OPERATION_LOOKUP_FAILED", "node operation lookup failed")
		return false
	}
	for i := range operations {
		op := &operations[i]
		if op.Spec.Action == "Join" && op.Spec.NodeName == rejoin.nodeName && !nodeOperationEnded(op.Status.Phase) {
			respondError(c, http.StatusConflict, "JOIN_IN_PROGRESS", "the node already has an active Join operation")
			return false
		}
	}
	return true
}

// rejoinModel is the model the robot rejoins as: the one it was admitted with, else the requested or the class's. A
// request settles a conflict between the admitted model and the class's only by naming the class's. On refusal it has
// answered.
func rejoinModel(c *gin.Context, original, requested, classModel string) (string, bool) {
	model := original
	switch {
	case original == "":
		model = cmp.Or(requested, classModel)
	case classModel != "" && original != classModel:
		if requested != classModel {
			respondError(c, http.StatusConflict, "ROBOT_MODEL_MISMATCH", "robot_model must resolve the existing model conflict by matching the NodeClass")
			return "", false
		}
		model = classModel
	case requested != "" && requested != original:
		respondError(c, http.StatusConflict, "ROBOT_MODEL_MISMATCH", "robot_model does not match the existing node identity")
		return "", false
	}
	if model == "" || classModel != model {
		respondError(c, http.StatusBadRequest, "ROBOT_MODEL_REQUIRED", "a registered RobotModel matching the NodeClass is required")
		return "", false
	}
	return model, true
}

func rejoinOperationName(nodeName, requestID string) string {
	digest := sha256.Sum256([]byte(nodeName + "\x00" + requestID))
	return "join-rejoin-" + hex.EncodeToString(digest[:8])
}

// respondRejoinPending answers 202 with the rejoin's NodeOperation, or what it will be while station-controller has
// not made it yet.
func (g *Gateway) respondRejoinPending(c *gin.Context, machine *stationv1alpha1.Machine, rejoin machineRejoin) {
	name := rejoinOperationName(rejoin.nodeName, rejoin.RequestID)
	data := map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeOperation", "metadata": map[string]any{"name": name, "namespace": rejoin.namespace},
		"spec": map[string]any{"requestID": "rejoin-" + rejoin.RequestID, "action": "Join", "nodeName": rejoin.nodeName, "clusterID": machine.Status.ClusterID,
			"admission": rejoin.nodeName, "nodeClass": rejoin.className, "requestedBy": machine.Spec.RejoinRequestedBy},
		"status": map[string]any{"phase": "Pending"}}
	operation, err := g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(rejoin.namespace).Get(c.Request.Context(), name, metav1.GetOptions{})
	if err == nil {
		data = safeNodeOperation(operation)
	} else if !apierrors.IsNotFound(err) {
		respondError(c, http.StatusBadGateway, "NODE_OPERATION_LOOKUP_FAILED", "node operation lookup failed")
		return
	}
	c.Header("Location", "/api/v1/station/node-operations/"+name+"?cluster_id="+rejoin.ClusterID)
	c.JSON(http.StatusAccepted, gin.H{"data": data})
}

// machineNamespace is where the Machines are: with the SiteNetwork.
const machineNamespace = "station-system"

// machineOperationLabel is on the NodeOperation that joins a Machine and names
// it, machineRequestAnnotation the Machine's generation it was started for
// (station-controller, MachineLabel and machineRequestAnnotation).
const (
	machineOperationLabel    = "station.rlark.io/machine"
	machineRequestAnnotation = "station.rlark.io/machine-generation"
)

// machineJoins are the NodeOperations and NodeJoins that join Machines, by the
// Machine: it keeps those of its earlier requests too.
func (g *Gateway) machineJoins(ctx context.Context) (map[string][]*stations.MachineJoin, error) {
	joins, err := listTyped[stationv1alpha1.NodeOperation](ctx, g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(""), metav1.ListOptions{LabelSelector: machineOperationLabel})
	if err != nil {
		return nil, err
	}
	joinOf := map[string][]*stations.MachineJoin{}
	for i := range joins {
		op := &joins[i]
		machineName := op.Labels[machineOperationLabel]
		joinOf[machineName] = append(joinOf[machineName], &stations.MachineJoin{
			Operation: op.Name, Generation: op.Annotations[machineRequestAnnotation], Phase: op.Status.Phase, Stage: op.Status.Stage,
			Action: op.Spec.Action, Holder: op.Spec.Holder,
		})
	}
	nodeJoins, err := g.kubeClient.RlinfV1alpha1().NodeJoins().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for i := range nodeJoins.Items {
		join := &nodeJoins.Items[i]
		machineName := join.Labels["station.rlark.io/machine"]
		if machineName == "" {
			continue
		}
		joinOf[machineName] = append(joinOf[machineName], stations.MachineJoinFromNodeJoin(join))
	}
	return joinOf, nil
}

// handleForgetMachine answers DELETE /api/v1/station/machines/:name: RLark
// forgets a machine that is not a node and whose join is not under way (one
// gone for good, or one to admit afresh), with its joins: a Machine found anew
// counts its generations from 1, and a join left of the same name would read
// as its own, already spent.
func (g *Gateway) handleForgetMachine(c *gin.Context) {
	ctx := c.Request.Context()
	machines := g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace)
	machine, err := machines.Get(ctx, c.Param("name"), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, "MACHINE_NOT_FOUND", "machine not found")
		return
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, "MACHINE_LOOKUP_FAILED", "machine lookup failed")
		return
	}
	joinOf, err := g.machineJoins(ctx)
	if err != nil {
		respondError(c, http.StatusBadGateway, "NODE_OPERATION_LOOKUP_FAILED", "node operation lookup failed")
		return
	}
	view := stations.MachineView(machine, joinOf, nil)
	if view.Phase == "Joined" || view.Joining {
		respondError(c, http.StatusConflict, "MACHINE_IN_USE", "the machine is a node or its join is under way: remove the node or let the join stop first")
		return
	}
	selector := metav1.ListOptions{LabelSelector: machineOperationLabel + "=" + machine.GetName()}
	operations := g.stationClient.Resource(stationidentity.NodeOperationGVR)
	list, err := operations.Namespace("").List(ctx, selector)
	if err != nil {
		respondError(c, http.StatusBadGateway, "NODE_OPERATION_LOOKUP_FAILED", "node operation lookup failed")
		return
	}
	for _, operation := range list.Items {
		if err := operations.Namespace(operation.GetNamespace()).Delete(ctx, operation.GetName(), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			respondError(c, http.StatusBadGateway, "NODE_OPERATION_DELETE_FAILED", "node operation delete failed")
			return
		}
	}
	nodeJoins, err := g.kubeClient.RlinfV1alpha1().NodeJoins().List(ctx, selector)
	if err != nil {
		respondError(c, http.StatusBadGateway, "NODE_JOIN_LOOKUP_FAILED", "node join lookup failed")
		return
	}
	for _, join := range nodeJoins.Items {
		if err := g.kubeClient.RlinfV1alpha1().NodeJoins().Delete(ctx, join.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			respondError(c, http.StatusBadGateway, "NODE_JOIN_DELETE_FAILED", "node join delete failed")
			return
		}
	}
	uid := machine.GetUID()
	if err := machines.Delete(ctx, machine.GetName(), metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
		respondError(c, http.StatusBadGateway, "MACHINE_DELETE_FAILED", "machine delete failed")
		return
	}
	log.FromContext(ctx).WithName("audit").Info("machine", "action", "forget", "actor", c.GetString(authSubjectKey), "machine", machine.GetName(), "phase", view.Phase, "problem", view.Problem, "operations", len(list.Items), "nodeJoins", len(nodeJoins.Items))
	c.JSON(http.StatusOK, gin.H{"name": machine.GetName()})
}

// handleWithdrawMachineJoin answers POST /api/v1/station/machines/:name/withdraw: a join or change of hands that
// stopped is taken back. The request goes first, so the stopped NodeOperation cannot start again; then the operation.
// A machine that is a node stays one, held as its NodeAdmission says; another is a found machine to admit again.
func (g *Gateway) handleWithdrawMachineJoin(c *gin.Context) {
	ctx := c.Request.Context()
	machines := g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace)
	machine, err := getTyped[stationv1alpha1.Machine](ctx, machines, c.Param("name"))
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, "MACHINE_NOT_FOUND", "machine not found")
		return
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, "MACHINE_LOOKUP_FAILED", "machine lookup failed")
		return
	}
	for retried := false; ; retried = true {
		if machine.Status.Phase != stationv1alpha1.MachineAdmitted || machine.Status.Operation == "" {
			respondError(c, http.StatusConflict, "MACHINE_JOIN_NOT_STOPPED", "the machine has no stopped join to withdraw")
			return
		}
		// Then status.operation names a NodeJoin, whose own clear also takes the admission back. Once that NodeJoin is gone
		// (its node was removed), only a withdrawal still can.
		if machine.Status.NodeJoin != nil {
			_, err := g.kubeClient.RlinfV1alpha1().NodeJoins().Get(ctx, machine.Status.Operation, metav1.GetOptions{})
			if err == nil {
				respondError(c, http.StatusConflict, "MACHINE_JOINS_OVER_SSH", "the machine joins over SSH: clear its join "+machine.Status.Operation+" instead")
				return
			}
			if !apierrors.IsNotFound(err) {
				respondError(c, http.StatusBadGateway, "NODE_JOIN_LOOKUP_FAILED", "node join lookup failed")
				return
			}
		}
		namespace, err := g.stationNamespace(c, machine.Status.ClusterID)
		if err != nil {
			return
		}
		operations := g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(namespace)
		operation, err := getTyped[stationv1alpha1.NodeOperation](ctx, operations, machine.Status.Operation)
		if err != nil && !apierrors.IsNotFound(err) {
			respondError(c, http.StatusBadGateway, "NODE_OPERATION_LOOKUP_FAILED", "node operation lookup failed")
			return
		}
		found := err == nil
		if found && operation.Status.Phase != "Blocked" && operation.Status.Phase != "Failed" {
			respondError(c, http.StatusConflict, "MACHINE_JOIN_NOT_STOPPED", "the join is under way: let it stop first")
			return
		}
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": machine.ResourceVersion}, "spec": map[string]any{"admit": nil}})
		if _, err := machines.Patch(ctx, machine.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
			// As for a rejoin: a status write only is judged once more, with the join it now names.
			if apierrors.IsConflict(err) && !retried {
				latest, readErr := getTyped[stationv1alpha1.Machine](ctx, machines, machine.Name)
				if readErr == nil && apiequality.Semantic.DeepEqual(latest.Spec, machine.Spec) {
					machine = latest
					continue
				}
			}
			respondError(c, http.StatusConflict, "MACHINE_CHANGED", "machine changed while its join was being withdrawn; try again")
			return
		}
		if found {
			uid := operation.UID
			if err := operations.Delete(ctx, operation.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
				respondError(c, http.StatusBadGateway, "NODE_OPERATION_DELETE_FAILED", "node operation delete failed")
				return
			}
		}
		log.FromContext(ctx).WithName("audit").Info("machine", "action", "withdraw-join", "actor", c.GetString(authSubjectKey), "machine", machine.Name, "operation", machine.Status.Operation)
		c.JSON(http.StatusOK, gin.H{"name": machine.Name})
		return
	}
}

// handleListMachines answers GET /api/v1/station/machines?site=&phase=: the
// machines RLark knows of, newest sighting first, and their classes.
func (g *Gateway) handleListMachines(c *gin.Context) {
	ctx := c.Request.Context()
	list, err := g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Machine request failed")
		return
	}
	typedClasses, err := listTyped[stationv1alpha1.NodeClass](ctx, g.stationClient.Resource(stationidentity.NodeClassGVR), metav1.ListOptions{})
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass request failed")
		return
	}
	classes := map[string]stations.MachineClass{}
	for i := range typedClasses {
		nc := &typedClasses[i]
		kind := string(nc.Spec.Kind)
		// NodeClasses made before spec.kind infer Robot from their labels.
		if kind == "" && (nc.Spec.Labels["rlark.io/robot-model"] != "" || nc.Spec.Labels["rlark.io/node-category"] == "robot") {
			kind = string(stationv1alpha1.MachineCategoryRobot)
		}
		var fingerprints []string
		if nc.Spec.Discovery != nil {
			fingerprints = nc.Spec.Discovery.HostKeyFingerprints
		}
		var naming map[string]any
		if nc.Spec.Naming != nil {
			naming, _ = runtime.DefaultUnstructuredConverter.ToUnstructured(nc.Spec.Naming)
		}
		class := stations.MachineClass{Kind: kind, Model: nc.Spec.Model, Labels: nc.Spec.Labels, Taints: nc.Spec.Taints, Naming: naming, HasDiscovery: nc.Spec.Discovery != nil, HostKeyFingerprints: fingerprints}
		if access, hasAccess, accessErr := g.nodeClassAccessOf(ctx, nc); accessErr != nil {
			respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass access status request failed")
			return
		} else if hasAccess {
			class.Access = &stations.MachineClassAccess{Entry: stations.MachineCredentialStatus{Configured: access.Entry.Configured}, Node: stations.MachineCredentialStatus{Configured: access.Node.Configured}}
			if access.Sudo != nil {
				class.Access.Sudo = &stations.MachineCredentialStatus{Configured: access.Sudo.Configured}
			}
		}
		classes[nc.Name] = class
	}
	joins, err := g.machineJoins(ctx)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeOperation request failed")
		return
	}
	site, phase := c.Query("site"), c.Query("phase")
	items := make([]stations.Machine, 0, len(list.Items))
	for i := range list.Items {
		if view := stations.MachineView(&list.Items[i], joins, classes); (site == "" || view.Site == site) && (phase == "" || view.Phase == phase) {
			items = append(items, view)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].LastSeen > items[j].LastSeen })
	c.JSON(http.StatusOK, gin.H{"items": items, "classes": classes})
}

// handleAdmitMachines answers POST /api/v1/station/machines/admit: the
// administrator's decision that the named machines are to be nodes of a
// cluster. It is written on each Machine (spec.admit) with who and when;
// station-controller names, admits and joins them. Each machine is answered
// for by itself: one that cannot be admitted does not hold the others back.
func (g *Gateway) handleAdmitMachines(c *gin.Context) {
	var request stations.MachineAdmissionRequest
	if !decodeOneJSON(c, maxNodeOperationRequestBytes, &request, false) {
		return
	}
	if err := request.Validate(); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	}
	ctx := c.Request.Context()
	// The cluster is a registered one; where its machines reach its API, Station API answers them.
	if _, err := g.stationNamespace(c, request.ClusterID); err != nil {
		return
	}
	joins, err := g.machineJoins(ctx)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeOperation request failed")
		return
	}
	answers := stations.AdmitMachines(ctx, request, joins,
		g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace),
		g.stationClient.Resource(stationidentity.NodeClassGVR),
		g.stationClient.Resource(stations.RobotModelsResource),
		c.GetString(authSubjectKey), time.Now())
	c.JSON(http.StatusOK, gin.H{"machines": answers})
}
