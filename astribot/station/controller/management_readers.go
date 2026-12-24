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

// readAdmission, readOperation and readEnrollment read one record of a node. Their errors name it and wrap the API's:
// apierrors.IsNotFound tells a missing one.
func readAdmission(ctx context.Context, reader client.Reader, namespace, name string) (*stationv1alpha1.NodeAdmission, error) {
	admission := &stationv1alpha1.NodeAdmission{}
	if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, admission); err != nil {
		return nil, fmt.Errorf("read NodeAdmission %s: %w", name, err)
	}
	return admission, nil
}

func readOperation(ctx context.Context, reader client.Reader, namespace, name string) (*stationv1alpha1.NodeOperation, error) {
	operation := &stationv1alpha1.NodeOperation{}
	if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, operation); err != nil {
		return nil, fmt.Errorf("read NodeOperation %s: %w", name, err)
	}
	return operation, nil
}

func readEnrollment(ctx context.Context, reader client.Reader, namespace, name string) (*stationv1alpha1.NetworkEnrollment, error) {
	enrollment := &stationv1alpha1.NetworkEnrollment{}
	if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, enrollment); err != nil {
		return nil, fmt.Errorf("read NetworkEnrollment %s: %w", name, err)
	}
	return enrollment, nil
}

// ManagementClusterResolver maps exactly one Cluster.spec.agentNamespace to its
// immutable Cluster object name. Duplicate claims fail closed.
type ManagementClusterResolver struct{ Reader client.Reader }

func (r ManagementClusterResolver) ClusterOfNamespace(ctx context.Context, namespace string) (string, error) {
	list := &rlarkv1alpha1.ClusterList{}
	if err := r.Reader.List(ctx, list); err != nil {
		return "", fmt.Errorf("list RLark Clusters: %w", err)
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
	cluster := &rlarkv1alpha1.Cluster{}
	if err := r.Reader.Get(ctx, types.NamespacedName{Name: clusterID}, cluster); apierrors.IsNotFound(err) {
		return "", ErrInvalidRegistration
	} else if err != nil {
		return "", fmt.Errorf("read RLark Cluster %s: %w", clusterID, err)
	}
	return cluster.Spec.AgentNamespace, nil
}

// ManagementNodeReadiness reads a namespaced RLark Node without trusting labels
// for Cluster membership; the caller supplies the already-verified Cluster scope.
type ManagementNodeReadiness struct{ Reader client.Reader }

func (r ManagementNodeReadiness) Ready(ctx context.Context, namespace, nodeName string) (bool, error) {
	node := managementNode(namespace, nodeName)
	if err := r.Reader.Get(ctx, client.ObjectKeyFromObject(node), node); apierrors.IsNotFound(err) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("read RLark Node %s/%s: %w", namespace, nodeName, err)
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
	enrollment, err := readEnrollment(ctx, r.Reader, namespace, nodeName)
	if apierrors.IsNotFound(err) {
		return false, nil
	} else if err != nil {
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
