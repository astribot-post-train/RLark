package v1alpha1

import "fmt"

// ClusterOfNamespace names the one Cluster of clusters that claims the agent namespace, "" when none does. Node records
// are named by node alone: in a namespace two Clusters claim, which the CRD allows, one's nodes would write the other's.
func ClusterOfNamespace(clusters []Cluster, namespace string) (string, error) {
	owner := ""
	for i := range clusters {
		if clusters[i].Spec.AgentNamespace != namespace {
			continue
		}
		if owner != "" {
			return "", fmt.Errorf("multiple RLark Clusters claim agent namespace %q", namespace)
		}
		owner = clusters[i].Name
	}
	return owner, nil
}

// OwnsNamespaceAlone says that the Cluster clusterID has the agent namespace, and no other Cluster claims it.
func OwnsNamespaceAlone(clusters []Cluster, clusterID, namespace string) bool {
	owner, err := ClusterOfNamespace(clusters, namespace)
	return err == nil && owner == clusterID
}
