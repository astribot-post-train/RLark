package stationapi

import (
	"context"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"k8s.io/client-go/dynamic"
)

// agentNamespace is the management namespace of a registered cluster's node records, by the RLark Cluster objects as they
// are now; labels are not used to establish membership.
func agentNamespace(ctx context.Context, management dynamic.Interface, clusterID string) (string, error) {
	resource := management.Resource(stationresource.RLarkClusterGVR)
	clusters, err := typedobject.ListAll[rlarkv1alpha1.Cluster](ctx, resource, "registered RLark Clusters")
	if err != nil {
		return "", err
	}
	for _, cluster := range clusters {
		if cluster.Name == clusterID {
			_, err := rlarkv1alpha1.ClusterOfNamespace(clusters, cluster.Spec.AgentNamespace)
			return cluster.Spec.AgentNamespace, err
		}
	}
	return "", stationidentity.ErrClusterNotRegistered
}
