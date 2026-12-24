package stations

import (
	"cmp"
	"slices"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// EnrollmentSummary is the counts of the site nodes in all and by cluster.
type EnrollmentSummary struct {
	enrollmentCounts
	OtherNodes  int              `json:"otherNodes"`
	ByPhase     map[string]int   `json:"byPhase"`
	Clusters    []clusterSummary `json:"clusters"`
	GeneratedAt string           `json:"generatedAt"`
}

type clusterSummary struct {
	ClusterID string `json:"clusterId"`
	Namespace string `json:"namespace"`
	enrollmentCounts
	Bound    int `json:"bound"`
	Offline  int `json:"offline"`
	Conflict int `json:"conflict"`
}

type enrollmentCounts struct {
	Total       int `json:"total"`
	Robots      int `json:"robots"`
	Alerts      int `json:"alerts"`
	DriverReady int `json:"driverReady"`
	CameraFault int `json:"cameraFault"`
	Occupied    int `json:"occupied"`
}

func (counts *enrollmentCounts) add(record *stationv1alpha1.NetworkEnrollment) {
	labels := record.Labels
	counts.Total++
	if labels[stationv1alpha1.RobotModelLabel] != "" || labels[rlarkv1alpha1.LabelNodeCategory] == "robot" {
		counts.Robots++
	}
	if AlertSeverity(record) > 0 {
		counts.Alerts++
	}
	if labels[stationv1alpha1.RobotPowerStateLabel] == "ready" {
		counts.DriverReady++
	}
	if cameraFault(record.Annotations) {
		counts.CameraFault++
	}
	if labels[RobotClaimLabel] != "" {
		counts.Occupied++
	}
}

// SummarizeEnrollments counts records that have their Nodes' metadata (MergeNode).
func SummarizeEnrollments(records []stationv1alpha1.NetworkEnrollment, now time.Time) EnrollmentSummary {
	summary := EnrollmentSummary{
		ByPhase:     map[string]int{"Bound": 0, "Offline": 0, "Conflict": 0, "Retired": 0, "Unknown": 0},
		Clusters:    []clusterSummary{},
		GeneratedAt: now.UTC().Format(time.RFC3339),
	}
	byCluster := map[string]*clusterSummary{}
	for i := range records {
		record := &records[i]
		cluster := byCluster[record.Spec.ClusterID]
		if cluster == nil {
			cluster = &clusterSummary{ClusterID: record.Spec.ClusterID, Namespace: record.Namespace}
			byCluster[record.Spec.ClusterID] = cluster
		}
		summary.add(record)
		cluster.add(record)
		phase := EnrollmentPhase(record)
		summary.ByPhase[phase]++
		switch phase {
		case "Bound":
			cluster.Bound++
		case "Offline":
			cluster.Offline++
		case "Conflict":
			cluster.Conflict++
		}
	}
	for _, cluster := range byCluster {
		summary.Clusters = append(summary.Clusters, *cluster)
	}
	summary.OtherNodes = summary.Total - summary.Robots
	slices.SortFunc(summary.Clusters, func(a, b clusterSummary) int { return cmp.Compare(a.ClusterID, b.ClusterID) })
	return summary
}
