package pathhealth

import (
	"slices"
	"time"

	"k8s.io/utils/ptr"
)

type Coverage struct {
	RegisteredNodes       int        `json:"registeredNodes"`
	ConfiguredProbes      int        `json:"configuredProbes"`
	FreshProbes           int        `json:"freshProbes"`
	ExpectedBusinessPaths int        `json:"expectedBusinessPaths"`
	FreshBusinessPaths    int        `json:"freshBusinessPaths"`
	Anomalies             int        `json:"anomalies"`
	ProbeUpdatedAt        *time.Time `json:"probeUpdatedAt"`
	BusinessUpdatedAt     *time.Time `json:"businessUpdatedAt"`
	BusinessRateBPS       *int64     `json:"businessRateBps"`
}

// CoverageOf counts the inventory's nodes in the scope (one node, else one cluster, else all) and what its paths report.
func CoverageOf(inventory Inventory, clusterID, nodeUID string) Coverage {
	var coverage Coverage
	for _, node := range inventory.Nodes {
		inScope := clusterID == "" || node.ClusterID == clusterID
		if nodeUID != "" {
			inScope = node.UID == nodeUID
		}
		if inScope {
			coverage.RegisteredNodes++
		}
	}
	for _, path := range inventory.Paths {
		coverage.addProbe(path)
		coverage.addBusiness(path)
	}
	return coverage
}

func (coverage *Coverage) addProbe(path Path) {
	if !path.ProbeConfigured {
		return
	}
	coverage.ConfiguredProbes++
	if path.Probe == nil || path.Probe.State != "fresh" {
		return
	}
	coverage.FreshProbes++
	coverage.ProbeUpdatedAt = later(coverage.ProbeUpdatedAt, path.Probe.LastUpdatedAt)
	if slices.Contains([]string{"degraded", "timeout", "unreachable"}, path.Health.ProbeState) {
		coverage.Anomalies++
	}
}

func (coverage *Coverage) addBusiness(path Path) {
	if !path.BusinessExpected {
		return
	}
	coverage.ExpectedBusinessPaths++
	if path.Business == nil || path.Business.State != "fresh" {
		return
	}
	coverage.FreshBusinessPaths++
	coverage.BusinessUpdatedAt = later(coverage.BusinessUpdatedAt, path.Business.LastUpdatedAt)
	sum := ptr.Deref(coverage.BusinessRateBPS, 0) + path.Business.UpBPS + path.Business.DownBPS
	coverage.BusinessRateBPS = ptr.To(min(maxRate, sum))
}

func later(latest *time.Time, updated time.Time) *time.Time {
	if latest == nil || updated.After(*latest) {
		return &updated
	}
	return latest
}
