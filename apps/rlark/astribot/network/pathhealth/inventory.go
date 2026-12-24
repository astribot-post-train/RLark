package pathhealth

import (
	"cmp"
	"sort"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
)

// InventoryOf is the clusters in use and their nodes, without paths.
func InventoryOf(clusters []rlarkv1alpha1.Cluster, nodes []rlarkv1alpha1.Node) Inventory {
	inventory := Inventory{Clusters: []ClusterRef{}, Nodes: []Node{}}
	owners := make(map[string]string, len(clusters))
	for _, cluster := range clusters {
		if !cluster.DeletionTimestamp.IsZero() || cluster.Spec.Delisted {
			continue
		}
		owners[cluster.Spec.AgentNamespace] = cluster.Name
		inventory.Clusters = append(inventory.Clusters, ClusterRef{ID: cluster.Name, Name: cmp.Or(cluster.Spec.DisplayName, cluster.Name)})
	}
	for _, node := range nodes {
		cluster, exists := owners[node.Namespace]
		if !exists || !node.DeletionTimestamp.IsZero() || node.UID == "" {
			continue
		}
		entry := Node{NodeRef: observability.NodeRef{ClusterID: cluster, Name: node.Name, UID: string(node.UID)}}
		connected := apimeta.FindStatusCondition(node.Status.Conditions, rlarkv1alpha1.ConditionTypeAgentConnected)
		if connected != nil && connected.Status != metav1.ConditionUnknown {
			entry.Online = ptr.To(connected.Status == metav1.ConditionTrue)
		}
		inventory.Nodes = append(inventory.Nodes, entry)
	}
	sort.Slice(inventory.Clusters, func(i, j int) bool { return inventory.Clusters[i].ID < inventory.Clusters[j].ID })
	sort.Slice(inventory.Nodes, func(i, j int) bool { return inventory.Nodes[i].UID < inventory.Nodes[j].UID })
	return inventory
}
