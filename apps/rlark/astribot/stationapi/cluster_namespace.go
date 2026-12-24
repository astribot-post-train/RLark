package stationapi

import (
	"context"
	"fmt"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
)

// agentNamespace is the management namespace of a registered cluster's node records, by the RLark Cluster objects as they
// are now; labels are not used to establish membership.
func agentNamespace(ctx context.Context, management dynamic.Interface, clusterID string) (string, error) {
	resource := management.Resource(stationidentity.RLarkClusterGVR)
	clusters, err := typedobject.List[rlarkv1alpha1.Cluster](ctx, resource, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("list registered RLark Clusters: %w", err)
	}
	// Node records are named by node alone: in a namespace two Clusters claim, which the CRD allows, one's nodes would
	// write the other's.
	namespace, claims := "", map[string]int{}
	for _, cluster := range clusters {
		claims[cluster.Spec.AgentNamespace]++
		if cluster.Name == clusterID {
			namespace = cluster.Spec.AgentNamespace
		}
	}
	if namespace == "" {
		return "", stationidentity.ErrClusterNotRegistered
	}
	if claims[namespace] > 1 {
		return "", fmt.Errorf("multiple RLark Clusters claim agent namespace %q", namespace)
	}
	return namespace, nil
}
