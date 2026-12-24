package stationidentity

import (
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// NodeNetworkSummary is the interface and addresses a node listing needs: no Station records, no peers.
type NodeNetworkSummary struct {
	State      string     `json:"state"`
	Interface  string     `json:"interface,omitempty"`
	Addresses  []string   `json:"addresses,omitempty"`
	ReportedAt *time.Time `json:"reportedAt,omitempty"`
}

// SummaryOf is the summary of a node's record, of the Node of this UID.
func SummaryOf(enrollment *v1alpha1.NetworkEnrollment, nodeUID string, now time.Time) NodeNetworkSummary {
	obs := enrollment.Status.Observation
	if enrollment.Spec.Retired || enrollment.Spec.NodeUID != nodeUID || obs == nil || obs.NodeUID != nodeUID {
		return NodeNetworkSummary{State: "unreported"}
	}
	reportedAt := obs.ReportedAt.Time
	// The summary shows no peers.
	if obs.Wireguard == nil {
		return NodeNetworkSummary{State: "unreported", ReportedAt: &reportedAt}
	}
	state := "current"
	if now.Sub(reportedAt) > 90*time.Second {
		state = "stale"
	}
	return NodeNetworkSummary{State: state, Interface: obs.Wireguard.Interface, Addresses: obs.Wireguard.Addresses, ReportedAt: &reportedAt}
}
