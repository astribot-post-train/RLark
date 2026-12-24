package gateway

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/workflow"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

const maxNodeOperationRequestBytes = 64 << 10

// nodeOperationCreateRequest asks for a node to be removed. Joins are not
// asked for here: station-controller makes them for the machines an
// administrator admits, and a machine joined by SSH runs its code's line.
type nodeOperationCreateRequest struct {
	ClusterID string `json:"cluster_id"`
	RequestID string `json:"request_id"`
	Action    string `json:"action"`
	NodeName  string `json:"node_name"`
	// NodeUID is the Node instance to remove; empty removes whatever is under the name.
	NodeUID string `json:"node_uid,omitempty"`
	// RecordOnly clears what RLark keeps of a name that has no Node, and is refused when there is one.
	RecordOnly bool `json:"record_only,omitempty"`
}

func (g *Gateway) handleCreateNodeOperation(c *gin.Context) {
	var request nodeOperationCreateRequest
	if !decodeOneJSON(c, maxNodeOperationRequestBytes, &request, false) {
		return
	}
	if err := validateNodeOperationCreate(request); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	}
	namespace, err := g.stationNamespace(c, request.ClusterID)
	if err != nil {
		return
	}
	ctx, name := c.Request.Context(), stationidentity.NodeOperationName(request.ClusterID, request.RequestID)
	if refused := g.removalRefusal(ctx, namespace, name, request); refused != nil {
		respondRefusal(c, refused)
		return
	}
	operation, replayed, refused := g.createRemoval(ctx, namespace, name, request, c.GetString(authSubjectKey))
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	if !replayed {
		// The record of the node's SSH join goes with the node.
		join := workflow.NodeJoinName(request.ClusterID, request.NodeName)
		err := g.kubeClient.RlinfV1alpha1().NodeJoins().Delete(ctx, join, metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			log.FromContext(ctx).Error(err, "delete the node's join record", "cluster", request.ClusterID, "node", request.NodeName)
		}
		c.Header("Location", "/api/v1/station/node-operations/"+name+"?cluster_id="+request.ClusterID)
	}
	c.JSON(http.StatusAccepted, safeNodeOperation(operation))
}

func validateNodeOperationCreate(r nodeOperationCreateRequest) error {
	if len(validation.IsDNS1123Subdomain(r.ClusterID)) != 0 || len(validation.IsDNS1123Subdomain(r.RequestID)) != 0 {
		return fmt.Errorf("cluster_id and request_id must be DNS subdomains")
	}
	if r.Action != "Remove" {
		return fmt.Errorf("unsupported node operation action: only Remove is asked for here")
	}
	if len(validation.IsDNS1123Subdomain(r.NodeName)) != 0 {
		return fmt.Errorf("node_name must be a DNS subdomain")
	}
	if strings.TrimSpace(r.NodeUID) != r.NodeUID {
		return fmt.Errorf("node_uid must not contain surrounding whitespace")
	}
	return nil
}

// removalRefusal is why the node is not removed now, by the operation of this name; nil when it may be.
func (g *Gateway) removalRefusal(ctx context.Context, namespace, name string, request nodeOperationCreateRequest) *refusal {
	if request.NodeUID == "" {
		record, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, g.enrollments(namespace), request.NodeName)
		if err != nil && !apierrors.IsNotFound(err) {
			return refuseUnavailable("Station API request failed")
		}
		if err == nil && stations.HasNodeUIDConflict(&record) {
			return refuseConflict("the node UID is ambiguous; clear the stale enrollment or specify the Node UID to remove")
		}
	}
	if request.RecordOnly {
		_, err := g.rlarkNodes(namespace).Get(ctx, request.NodeName, metav1.GetOptions{})
		if err == nil {
			return refuseConflict("the node is in the cluster: only the record of a name without a node is cleared here")
		}
		if !apierrors.IsNotFound(err) {
			return refuseUnavailable("Station API request failed")
		}
	}
	// One removal at a time per node: a second operation while one is still
	// pending or running would power, drain, reset, and delete concurrently.
	// A terminal failure may be retried with a new request ID.
	removals, err := g.activeNodeOperations(ctx, namespace, request.NodeName, "Remove")
	if err != nil {
		return refuseUnavailable("node operations could not be listed")
	}
	for _, other := range removals {
		if other != name {
			return refuse(http.StatusConflict, "NODE_OPERATION_IN_PROGRESS",
				fmt.Sprintf("node %s already has a removal in progress (%s); wait for it to finish or retry after it stops", request.NodeName, other))
		}
	}
	return nil
}

// activeNodeOperations names the node's operations of the action that have not ended.
func (g *Gateway) activeNodeOperations(ctx context.Context, namespace, nodeName, action string) ([]string, error) {
	operations, err := typedobject.List[stationv1alpha1.NodeOperation](ctx, g.nodeOperations(namespace), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var active []string
	for i := range operations {
		op := &operations[i]
		if op.Spec.Action == action && op.Spec.NodeName == nodeName && !nodeOperationEnded(op.Status.Phase) {
			active = append(active, op.Name)
		}
	}
	return active, nil
}

func nodeOperationEnded(phase string) bool {
	return phase == "Succeeded" || phase == "Failed" || phase == "Blocked"
}

// createRemoval asks station-controller for the removal, which logs in nowhere: the node is reset from inside its
// cluster. Without a UID it is of whatever is under the name: the Node its cluster has then, or what RLark keeps of a
// name that has none (a join that never finished). The same request made again is answered with its operation.
func (g *Gateway) createRemoval(
	ctx context.Context, namespace, name string, request nodeOperationCreateRequest, actor string,
) (operation *unstructured.Unstructured, replayed bool, refused *refusal) {
	spec, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(&stationv1alpha1.NodeOperationSpec{
		RequestID: request.RequestID, Action: request.Action, ClusterID: request.ClusterID,
		NodeName: request.NodeName, NodeUID: request.NodeUID, RequestedBy: actor,
	})
	want := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	want.SetGroupVersionKind(stationv1alpha1.GroupVersion.WithKind("NodeOperation"))
	want.SetName(name)
	want.SetNamespace(namespace)

	operations := g.nodeOperations(namespace)
	created, err := operations.Create(ctx, want, metav1.CreateOptions{})
	if err == nil {
		return created, false, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, false, refuseUnavailable("node operation could not be created")
	}
	existing, err := operations.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, false, refuseUnavailable("node operation lookup failed")
	}
	if !apiequality.Semantic.DeepEqual(existing.Object["spec"], any(spec)) {
		return nil, false, refuseConflict("request ID is already used for a different operation")
	}
	return existing, true, nil
}

func safeNodeOperation(op *unstructured.Unstructured) map[string]any {
	metadata := map[string]any{
		"name": op.GetName(), "namespace": op.GetNamespace(), "uid": op.GetUID(), "creationTimestamp": op.GetCreationTimestamp(),
	}
	// What a removal's PowerOff stage found (station-controller, RobotPowerOff).
	if note := op.GetAnnotations()[stationv1alpha1.PowerOffAnnotation]; note != "" {
		metadata["annotations"] = map[string]string{stationv1alpha1.PowerOffAnnotation: note}
	}
	return map[string]any{
		"apiVersion": op.GetAPIVersion(), "kind": op.GetKind(), "metadata": metadata,
		"spec": op.Object["spec"], "status": op.Object["status"],
	}
}

func (g *Gateway) handleGetNodeOperation(c *gin.Context) {
	_, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	op, err := g.nodeOperations(namespace).Get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if refused := refuseLookup(err, "node operation not found", "node operation lookup failed"); refused != nil {
		respondRefusal(c, refused)
		return
	}
	c.JSON(http.StatusOK, safeNodeOperation(op))
}

func (g *Gateway) handleListNodeOperations(c *gin.Context) {
	_, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	options, ok := pageOptions(c, 100)
	if !ok {
		return
	}
	items, err := g.nodeOperations(namespace).List(c.Request.Context(), options)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "node operations lookup failed")
		return
	}
	out := make([]map[string]any, 0, len(items.Items))
	for i := range items.Items {
		out = append(out, safeNodeOperation(&items.Items[i]))
	}
	c.JSON(http.StatusOK, gin.H{"items": out, "continue": items.GetContinue()})
}
