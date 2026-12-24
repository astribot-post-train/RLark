package stationapi

import (
	"context"
	"fmt"
	"slices"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
)

// ObservationNamespaceResolver maps a trusted RLark cluster ID to its management-plane agentNamespace.
type ObservationNamespaceResolver interface {
	ResolveObservationNamespace(context.Context, string) (string, error)
}

// KubernetesClusterNamespaceResolver reads the current RLark Cluster objects on every call; labels are not used to
// establish membership.
type KubernetesClusterNamespaceResolver struct{ Client dynamic.Interface }

func (r KubernetesClusterNamespaceResolver) ResolveObservationNamespace(ctx context.Context, clusterID string) (string, error) {
	clusters, err := typedobject.List[rlarkv1alpha1.Cluster](ctx, r.Client.Resource(stationidentity.RLarkClusterGVR), metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("list registered RLark Clusters: %w", err)
	}
	index := slices.IndexFunc(clusters, func(cluster rlarkv1alpha1.Cluster) bool { return cluster.Name == clusterID })
	if index < 0 || clusters[index].Spec.AgentNamespace == "" {
		return "", stationidentity.ErrClusterNotRegistered
	}
	namespace := clusters[index].Spec.AgentNamespace
	// Node records are named by node alone: in a namespace two Clusters claim, one's nodes would write the other's.
	if !stationidentity.OwnsNamespaceAlone(clusters, clusterID, namespace) {
		return "", fmt.Errorf("multiple RLark Clusters claim agent namespace %q", namespace)
	}
	return namespace, nil
}
