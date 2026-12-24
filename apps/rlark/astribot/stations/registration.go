package stations

import (
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// OwnsNamespaceAlone says that the Cluster clusterID has the agent namespace, and no other Cluster claims it.
func OwnsNamespaceAlone(clusters []rlarkv1alpha1.Cluster, clusterID, namespace string) bool {
	owned := false
	for _, cluster := range clusters {
		if cluster.Spec.AgentNamespace != namespace {
			continue
		}
		if cluster.Name != clusterID {
			return false
		}
		owned = true
	}
	return owned
}

// EnrollmentOf says whether the record is the enrollment, not retired, of that Node instance in that cluster.
func EnrollmentOf(record *stationv1alpha1.NetworkEnrollment, clusterID, nodeUID string) bool {
	return !record.Spec.Retired && record.Spec.ClusterID == clusterID && record.Spec.NodeUID == nodeUID
}
