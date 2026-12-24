package observe

import (
	"context"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/objects"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
)

// ReadCluster is the management plane's Cluster name.
func ReadCluster(ctx context.Context, management dynamic.Interface, name string) (rlark.Cluster, error) {
	return objects.Get[rlark.Cluster](ctx, management.Resource(objects.ClusterGVR), name)
}

// Clusters are the management plane's Clusters by their names.
func Clusters(ctx context.Context, management dynamic.Interface) (map[string]rlark.Cluster, error) {
	list, err := objects.List[rlark.Cluster](ctx, management.Resource(objects.ClusterGVR), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	clusters := make(map[string]rlark.Cluster, len(list))
	for _, cluster := range list {
		clusters[cluster.Name] = cluster
	}
	return clusters, nil
}

// Addons are the Addons of the cluster whose objects the management plane keeps in namespace.
func Addons(ctx context.Context, management dynamic.Interface, namespace string) ([]rlark.Addon, error) {
	return objects.List[rlark.Addon](ctx, management.Resource(objects.AddonGVR).Namespace(namespace), metav1.ListOptions{})
}

// ReadSiteNetwork is the site's one SiteNetwork.
func ReadSiteNetwork(ctx context.Context, management dynamic.Interface) (stationv1alpha1.SiteNetwork, error) {
	return objects.Get[stationv1alpha1.SiteNetwork](ctx, management.Resource(stationidentity.SiteNetworkGVR).Namespace(identity.StationNamespace), "default")
}
