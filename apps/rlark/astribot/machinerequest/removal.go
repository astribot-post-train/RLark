package machinerequest

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/workflow"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// RemovalRequest asks for a node to be removed. Joins are not asked for here: station-controller makes them for the
// machines an administrator admits, and a machine joined by SSH runs its code's line.
type RemovalRequest struct {
	ClusterID string `json:"cluster_id"`
	RequestID string `json:"request_id"`
	Action    string `json:"action"`
	NodeName  string `json:"node_name"`
	// NodeUID is the Node instance to remove; empty removes whatever is under the name.
	NodeUID string `json:"node_uid,omitempty"`
	// RecordOnly clears what RLark keeps of a name that has no Node, and is refused when there is one.
	RecordOnly bool `json:"record_only,omitempty"`
}

func (r RemovalRequest) validate() *refuse.Refusal {
	switch {
	case len(validation.IsDNS1123Subdomain(r.ClusterID)) != 0 || len(validation.IsDNS1123Subdomain(r.RequestID)) != 0:
		return refuse.Invalid("cluster_id and request_id must be DNS subdomains")
	case r.Action != stationv1alpha1.NodeOperationRemove:
		return refuse.Invalid("unsupported node operation action: only Remove is asked for here")
	case len(validation.IsDNS1123Subdomain(r.NodeName)) != 0:
		return refuse.Invalid("node_name must be a DNS subdomain")
	case strings.TrimSpace(r.NodeUID) != r.NodeUID:
		return refuse.Invalid("node_uid must not contain surrounding whitespace")
	}
	return nil
}

// Remove asks station-controller for the removal and answers its NodeOperation; created is false for the same request
// made again.
func (s Service) Remove(
	ctx context.Context, request RemovalRequest, actor string,
) (operation *unstructured.Unstructured, created bool, refused *refuse.Refusal) {
	if refused := request.validate(); refused != nil {
		return nil, false, refused
	}
	namespace, refused := s.AgentNamespace(ctx, request.ClusterID)
	if refused != nil {
		return nil, false, refused
	}
	name := stationidentity.NodeOperationName(request.ClusterID, request.RequestID)
	if refused := s.removalRefusal(ctx, namespace, name, request); refused != nil {
		return nil, false, refused
	}
	operation, created, refused = s.createRemoval(ctx, namespace, name, request, actor)
	if created {
		// The record of the node's SSH join goes with the node.
		err := s.NodeJoins.Delete(ctx, workflow.NodeJoinName(request.ClusterID, request.NodeName), metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			log.FromContext(ctx).Error(err, "delete the node's join record", "cluster", request.ClusterID, "node", request.NodeName)
		}
	}
	return operation, created, refused
}

// removalRefusal is why the node is not removed now, by the operation of this name; nil when it may be.
func (s Service) removalRefusal(ctx context.Context, namespace, name string, request RemovalRequest) *refuse.Refusal {
	if request.NodeUID == "" {
		record, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, s.Enrollments(namespace), request.NodeName)
		if err != nil && !apierrors.IsNotFound(err) {
			return refuse.Unavailable("Station API request failed")
		}
		if err == nil && stations.HasNodeUIDConflict(&record) {
			return refuse.Conflict("the node UID is ambiguous; clear the stale enrollment or specify the Node UID to remove")
		}
	}
	if request.RecordOnly {
		_, err := s.Nodes(namespace).Get(ctx, request.NodeName, metav1.GetOptions{})
		if err == nil {
			return refuse.Conflict("the node is in the cluster: only the record of a name without a node is cleared here")
		}
		if !apierrors.IsNotFound(err) {
			return refuse.Unavailable("Station API request failed")
		}
	}
	// One removal at a time per node: a second operation while one is still pending or running would power, drain, reset,
	// and delete concurrently. A terminal failure may be retried with a new request ID.
	removals, err := s.ActiveOperations(ctx, namespace, request.NodeName, stationv1alpha1.NodeOperationRemove)
	if err != nil {
		return refuse.Unavailable("node operations could not be listed")
	}
	for _, other := range removals {
		if other != name {
			return refuse.New(http.StatusConflict, "NODE_OPERATION_IN_PROGRESS",
				fmt.Sprintf("node %s already has a removal in progress (%s); wait for it to finish or retry after it stops", request.NodeName, other))
		}
	}
	return nil
}

// createRemoval makes the NodeOperation, which logs in nowhere: the node is reset from inside its cluster. Without a
// UID it is of whatever is under the name: the Node its cluster has then, or what RLark keeps of a name that has none
// (a join that never finished). The same request made again is answered with its operation.
func (s Service) createRemoval(
	ctx context.Context, namespace, name string, request RemovalRequest, actor string,
) (operation *unstructured.Unstructured, created bool, refused *refuse.Refusal) {
	spec, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(&stationv1alpha1.NodeOperationSpec{
		RequestID: request.RequestID, Action: request.Action, ClusterID: request.ClusterID,
		NodeName: request.NodeName, NodeUID: request.NodeUID, RequestedBy: actor,
	})
	want := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": stationv1alpha1.GroupVersion.String(), "kind": "NodeOperation",
		"metadata": map[string]any{"name": name, "namespace": namespace}, "spec": spec,
	}}
	operations := s.Operations(namespace)
	operation, err := operations.Create(ctx, want, metav1.CreateOptions{})
	if err == nil {
		return operation, true, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, false, refuse.Unavailable("node operation could not be created")
	}
	existing, err := operations.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, false, refuse.Unavailable("node operation lookup failed")
	}
	if !apiequality.Semantic.DeepEqual(existing.Object["spec"], any(spec)) {
		return nil, false, refuse.Conflict("request ID is already used for a different operation")
	}
	return existing, false, nil
}
