package controller

import (
	"context"
	"errors"
	"fmt"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ErrInvalidRegistration indicates that a namespace is not mapped to the supplied cluster.
var ErrInvalidRegistration = errors.New("invalid cluster registration")

// ClusterResolver names the cluster registered with a management namespace, from trusted server-side registration only.
type ClusterResolver interface {
	ClusterOfNamespace(ctx context.Context, namespace string) (clusterID string, err error)
}

// NodeReadiness reads the RLark Node projection in a registered cluster's namespace.
type NodeReadiness interface {
	Ready(ctx context.Context, namespace, nodeName string) (bool, error)
}

// managementNode is the management plane's (RLark's) Node of a member Node.
func managementNode(namespace, name string) *rlarkv1alpha1.Node {
	return &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

// readRecord reads one record of the management plane into record. Its error names the record and wraps the API's.
func readRecord[T client.Object](ctx context.Context, reader client.Reader, kind, namespace, name string, record T) (T, error) {
	if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, record); err != nil {
		var none T
		return none, fmt.Errorf("read %s %s: %w", kind, name, err)
	}
	return record, nil
}

// listRecords lists records of the management plane into list; what names them in its error.
func listRecords[T client.ObjectList](
	ctx context.Context, reader client.Reader, what string, list T, options ...client.ListOption,
) (T, error) {
	if err := reader.List(ctx, list, options...); err != nil {
		return list, fmt.Errorf("list %s: %w", what, err)
	}
	return list, nil
}

// orNone answers a record that is missing with nil instead of an error.
func orNone[T any](record *T, err error) (*T, error) {
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return record, err
}

func readManagementNode(ctx context.Context, reader client.Reader, namespace, name string) (*rlarkv1alpha1.Node, error) {
	return readRecord(ctx, reader, "RLark Node", namespace, name, &rlarkv1alpha1.Node{})
}

func readNodeClass(ctx context.Context, reader client.Reader, name string) (*stationv1alpha1.NodeClass, error) {
	return readRecord(ctx, reader, "NodeClass", "", name, &stationv1alpha1.NodeClass{})
}

func readSiteNetwork(ctx context.Context, reader client.Reader, name types.NamespacedName) (*stationv1alpha1.SiteNetwork, error) {
	return readRecord(ctx, reader, "SiteNetwork", name.Namespace, name.Name, &stationv1alpha1.SiteNetwork{})
}

func readAdmission(ctx context.Context, reader client.Reader, namespace, name string) (*stationv1alpha1.NodeAdmission, error) {
	return readRecord(ctx, reader, "NodeAdmission", namespace, name, &stationv1alpha1.NodeAdmission{})
}

func readOperation(ctx context.Context, reader client.Reader, namespace, name string) (*stationv1alpha1.NodeOperation, error) {
	return readRecord(ctx, reader, "NodeOperation", namespace, name, &stationv1alpha1.NodeOperation{})
}

func readEnrollment(ctx context.Context, reader client.Reader, namespace, name string) (*stationv1alpha1.NetworkEnrollment, error) {
	return readRecord(ctx, reader, "NetworkEnrollment", namespace, name, &stationv1alpha1.NetworkEnrollment{})
}

// ManagementClusterResolver maps exactly one Cluster.spec.agentNamespace to its
// immutable Cluster object name. Duplicate claims fail closed.
type ManagementClusterResolver struct{ Reader client.Reader }

func (r ManagementClusterResolver) ClusterOfNamespace(ctx context.Context, namespace string) (string, error) {
	list, err := listRecords(ctx, r.Reader, "RLark Clusters", &rlarkv1alpha1.ClusterList{})
	if err != nil {
		return "", err
	}
	clusterID := ""
	for i := range list.Items {
		if list.Items[i].Spec.AgentNamespace != namespace {
			continue
		}
		if clusterID != "" {
			return "", fmt.Errorf("multiple RLark Clusters claim agent namespace %q", namespace)
		}
		clusterID = list.Items[i].Name
	}
	if clusterID == "" {
		return "", ErrInvalidRegistration
	}
	return clusterID, nil
}

// Namespace returns the management namespace of a registered cluster.
func (r ManagementClusterResolver) Namespace(ctx context.Context, clusterID string) (string, error) {
	cluster, err := orNone(readRecord(ctx, r.Reader, "RLark Cluster", "", clusterID, &rlarkv1alpha1.Cluster{}))
	if err != nil {
		return "", err
	}
	if cluster == nil {
		return "", ErrInvalidRegistration
	}
	return cluster.Spec.AgentNamespace, nil
}

// ManagementNodeReadiness reads a namespaced RLark Node without trusting labels
// for Cluster membership; the caller supplies the already-verified Cluster scope.
type ManagementNodeReadiness struct{ Reader client.Reader }

func (r ManagementNodeReadiness) Ready(ctx context.Context, namespace, nodeName string) (bool, error) {
	node, err := orNone(readManagementNode(ctx, r.Reader, namespace, nodeName))
	if node == nil || err != nil {
		return false, err
	}
	return apimeta.IsStatusConditionTrue(node.Status.Conditions, "Ready"), nil
}

// StationJoinedReadiness combines the node's record with the management Node
// condition: the record is of this Node UID and its node reports (Bound). A
// same-named RLark Node alone is not identity. A record still of the name's
// earlier Node is waited for; one in Conflict will not pass to this Node.
type StationJoinedReadiness struct {
	Reader client.Reader
	Nodes  NodeReadiness
}

func (r StationJoinedReadiness) Ready(ctx context.Context, namespace, nodeName, nodeUID string) (bool, error) {
	enrollment, err := orNone(readEnrollment(ctx, r.Reader, namespace, nodeName))
	if enrollment == nil || err != nil {
		return false, err
	}
	if nodeState(enrollment) == stationv1alpha1.NodeStateConflict {
		return false, fmt.Errorf("%w: the record of %s is of Node UID %s; delete the record and the node registers again",
			ErrNodeIdentityChanged, nodeName, enrollment.Spec.NodeUID)
	}
	if enrollment.Spec.Retired || enrollment.Spec.NodeUID != nodeUID || nodeState(enrollment) != stationv1alpha1.NodeStateBound {
		return false, nil
	}
	return r.Nodes.Ready(ctx, namespace, nodeName)
}
