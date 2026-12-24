package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// machineNamespace is where the Machines are: with the SiteNetwork.
const machineNamespace = "station-system"

// machineOperationLabel is on the NodeOperation that joins a Machine and names
// it, machineRequestAnnotation the Machine's generation it was started for
// (station-controller, MachineLabel and machineRequestAnnotation).
const (
	machineOperationLabel    = "station.rlark.io/machine"
	machineRequestAnnotation = "station.rlark.io/machine-generation"
)

func respondMachineLookupError(c *gin.Context, err error) {
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, "MACHINE_NOT_FOUND", "machine not found")
		return
	}
	respondError(c, http.StatusBadGateway, "MACHINE_LOOKUP_FAILED", "machine lookup failed")
}

// changeMachineSpec writes the change of the Machine's spec that judge asks for, as long as nothing of the Machine
// changed since it was judged; a nil change writes nothing. Discovery and the Machine's reconciler write its status all
// the time, so a write that met only that is judged once more; a changed spec is another asker's. It answers the
// Machine as last read, and why it was not written.
func (g *Gateway) changeMachineSpec(ctx context.Context, machine *stationv1alpha1.Machine, judge func(*stationv1alpha1.Machine) (map[string]any, *refusal)) (*stationv1alpha1.Machine, *refusal, error) {
	machines := g.machines()
	for retried := false; ; retried = true {
		change, refused := judge(machine)
		if refused != nil || change == nil {
			return machine, refused, nil
		}
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": machine.ResourceVersion}, "spec": change})
		_, patchErr := machines.Patch(ctx, machine.Name, types.MergePatchType, patch, metav1.PatchOptions{})
		if patchErr == nil {
			return machine, nil, nil
		}
		latest, readErr := getTyped[stationv1alpha1.Machine](ctx, machines, machine.Name)
		if readErr != nil {
			return machine, nil, patchErr
		}
		onlyStatusMoved := apierrors.IsConflict(patchErr) && apiequality.Semantic.DeepEqual(latest.Spec, machine.Spec)
		machine = &latest
		if retried || !onlyStatusMoved {
			return machine, nil, patchErr
		}
	}
}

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
		machineName := join.Labels[machineOperationLabel]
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
	machines := g.machines()
	machine, err := machines.Get(ctx, c.Param("name"), metav1.GetOptions{})
	if err != nil {
		respondMachineLookupError(c, err)
		return
	}
	joinOf, err := g.machineJoins(ctx)
	if err != nil {
		respondRefusal(c, errNodeOperationLookup)
		return
	}
	view := stations.MachineView(machine, joinOf, nil)
	if view.Phase == "Joined" || view.Joining {
		respondError(c, http.StatusConflict, "MACHINE_IN_USE", "the machine is a node or its join is under way: remove the node or let the join stop first")
		return
	}
	operations, nodeJoins, refused := g.deleteMachineJoins(ctx, machine.GetName())
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	uid := machine.GetUID()
	if err := machines.Delete(ctx, machine.GetName(), metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
		respondError(c, http.StatusBadGateway, "MACHINE_DELETE_FAILED", "machine delete failed")
		return
	}
	log.FromContext(ctx).WithName("audit").Info("machine", "action", "forget", "actor", c.GetString(authSubjectKey), "machine", machine.GetName(),
		"phase", view.Phase, "problem", view.Problem, "operations", operations, "nodeJoins", nodeJoins)
	c.JSON(http.StatusOK, gin.H{"name": machine.GetName()})
}

// deleteMachineJoins deletes the NodeOperations and NodeJoins that joined the Machine and counts them.
func (g *Gateway) deleteMachineJoins(ctx context.Context, machineName string) (operations, nodeJoins int, refused *refusal) {
	selector := metav1.ListOptions{LabelSelector: machineOperationLabel + "=" + machineName}
	operationClient := g.stationClient.Resource(stationidentity.NodeOperationGVR)
	operationList, err := operationClient.Namespace("").List(ctx, selector)
	if err != nil {
		return 0, 0, errNodeOperationLookup
	}
	for _, operation := range operationList.Items {
		if err := operationClient.Namespace(operation.GetNamespace()).Delete(ctx, operation.GetName(), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return 0, 0, refuse(http.StatusBadGateway, "NODE_OPERATION_DELETE_FAILED", "node operation delete failed")
		}
	}
	joinClient := g.kubeClient.RlinfV1alpha1().NodeJoins()
	joinList, err := joinClient.List(ctx, selector)
	if err != nil {
		return 0, 0, refuse(http.StatusBadGateway, "NODE_JOIN_LOOKUP_FAILED", "node join lookup failed")
	}
	for _, join := range joinList.Items {
		if err := joinClient.Delete(ctx, join.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return 0, 0, refuse(http.StatusBadGateway, "NODE_JOIN_DELETE_FAILED", "node join delete failed")
		}
	}
	return len(operationList.Items), len(joinList.Items), nil
}

// handleWithdrawMachineJoin answers POST /api/v1/station/machines/:name/withdraw: a join or change of hands that
// stopped is taken back. The request goes first, so the stopped NodeOperation cannot start again; then the operation.
// A machine that is a node stays one, held as its NodeAdmission says; another is a found machine to admit again.
func (g *Gateway) handleWithdrawMachineJoin(c *gin.Context) {
	ctx := c.Request.Context()
	found, err := getTyped[stationv1alpha1.Machine](ctx, g.machines(), c.Param("name"))
	if err != nil {
		respondMachineLookupError(c, err)
		return
	}
	var operation *stationv1alpha1.NodeOperation
	machine, refused, err := g.changeMachineSpec(ctx, &found, func(machine *stationv1alpha1.Machine) (change map[string]any, refused *refusal) {
		operation, refused = g.stoppedMachineJoin(ctx, machine)
		return map[string]any{"admit": nil}, refused
	})
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	if err != nil {
		respondError(c, http.StatusConflict, "MACHINE_CHANGED", "machine changed while its join was being withdrawn; try again")
		return
	}
	g.finishWithdrawal(c, machine, operation)
}

// stoppedMachineJoin is the stopped NodeOperation the Machine's status names, nil once that is gone. A join that did
// not stop, or that is not withdrawn here, is refused.
func (g *Gateway) stoppedMachineJoin(ctx context.Context, machine *stationv1alpha1.Machine) (*stationv1alpha1.NodeOperation, *refusal) {
	if machine.Status.Phase != stationv1alpha1.MachineAdmitted || machine.Status.Operation == "" {
		return nil, refuse(http.StatusConflict, "MACHINE_JOIN_NOT_STOPPED", "the machine has no stopped join to withdraw")
	}
	// Then status.operation names a NodeJoin, whose own clear also takes the admission back. Once that NodeJoin is gone
	// (its node was removed), only a withdrawal still can.
	if machine.Status.NodeJoin != nil {
		_, err := g.kubeClient.RlinfV1alpha1().NodeJoins().Get(ctx, machine.Status.Operation, metav1.GetOptions{})
		if err == nil {
			return nil, refuse(http.StatusConflict, "MACHINE_JOINS_OVER_SSH", "the machine joins over SSH: clear its join "+machine.Status.Operation+" instead")
		}
		if !apierrors.IsNotFound(err) {
			return nil, refuse(http.StatusBadGateway, "NODE_JOIN_LOOKUP_FAILED", "node join lookup failed")
		}
	}
	namespace, refused := g.agentNamespace(ctx, machine.Status.ClusterID)
	if refused != nil {
		return nil, refused
	}
	operation, err := getTyped[stationv1alpha1.NodeOperation](ctx, g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(namespace), machine.Status.Operation)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errNodeOperationLookup
	}
	if operation.Status.Phase != "Blocked" && operation.Status.Phase != "Failed" {
		return nil, refuse(http.StatusConflict, "MACHINE_JOIN_NOT_STOPPED", "the join is under way: let it stop first")
	}
	return &operation, nil
}

// finishWithdrawal deletes the stopped operation of a Machine whose request is taken back.
func (g *Gateway) finishWithdrawal(c *gin.Context, machine *stationv1alpha1.Machine, operation *stationv1alpha1.NodeOperation) {
	ctx := c.Request.Context()
	if operation != nil {
		operations := g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(operation.Namespace)
		if err := operations.Delete(ctx, operation.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &operation.UID}}); err != nil && !apierrors.IsNotFound(err) {
			respondError(c, http.StatusBadGateway, "NODE_OPERATION_DELETE_FAILED", "node operation delete failed")
			return
		}
	}
	log.FromContext(ctx).WithName("audit").Info("machine", "action", "withdraw-join", "actor", c.GetString(authSubjectKey),
		"machine", machine.Name, "operation", machine.Status.Operation)
	c.JSON(http.StatusOK, gin.H{"name": machine.Name})
}

// handleListMachines answers GET /api/v1/station/machines?site=&phase=: the
// machines RLark knows of, newest sighting first, and their classes.
func (g *Gateway) handleListMachines(c *gin.Context) {
	ctx := c.Request.Context()
	list, err := g.machines().List(ctx, metav1.ListOptions{})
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
		class := machineClass(nc)
		if access, hasAccess, accessErr := g.nodeClassAccessOf(ctx, nc); accessErr != nil {
			respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass access status request failed")
			return
		} else if hasAccess {
			class.Access = &access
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

// machineClass is what the list shows of a NodeClass, without its passwords.
func machineClass(nc *stationv1alpha1.NodeClass) stations.MachineClass {
	kind, _ := nc.Identity()
	class := stations.MachineClass{Kind: string(kind), Model: nc.Spec.Model, Labels: nc.Spec.Labels, Taints: nc.Spec.Taints, HasDiscovery: nc.Spec.Discovery != nil}
	if nc.Spec.Discovery != nil {
		class.HostKeyFingerprints = nc.Spec.Discovery.HostKeyFingerprints
	}
	if nc.Spec.Naming != nil {
		class.Naming, _ = runtime.DefaultUnstructuredConverter.ToUnstructured(nc.Spec.Naming)
	}
	return class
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
		g.machines(),
		g.stationClient.Resource(stationidentity.NodeClassGVR),
		g.stationClient.Resource(stations.RobotModelsResource),
		c.GetString(authSubjectKey), time.Now())
	c.JSON(http.StatusOK, gin.H{"machines": answers})
}
