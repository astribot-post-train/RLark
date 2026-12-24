package stationidentity

import (
	"context"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
)

// NodeNetworkRequest asks Station API for the NodeNetworkSummary of a node.
type NodeNetworkRequest struct {
	ClusterID string `json:"cluster_id"`
	NodeName  string `json:"node_name"`
}

// NodeNetworkSummary is the interface and addresses a node listing needs: no Station records, no peers.
type NodeNetworkSummary struct {
	State      string     `json:"state"`
	Interface  string     `json:"interface,omitempty"`
	Addresses  []string   `json:"addresses,omitempty"`
	ReportedAt *time.Time `json:"reportedAt,omitempty"`
}

// ReadNodeNetwork is the summary of the record of the node, as far as it is of the Node of this UID: a record of another
// Node, or of a removed one, is no report of it.
func ReadNodeNetwork(
	ctx context.Context, enrollments dynamic.ResourceInterface, nodeName, nodeUID string, now time.Time,
) (NodeNetworkSummary, error) {
	enrollment, err := typedobject.Get[v1alpha1.NetworkEnrollment](ctx, enrollments, nodeName)
	if err != nil && !apierrors.IsNotFound(err) {
		return NodeNetworkSummary{}, err
	}
	obs := enrollment.Status.Observation
	if enrollment.Spec.Retired || enrollment.Spec.NodeUID != nodeUID || obs == nil || obs.NodeUID != nodeUID {
		return NodeNetworkSummary{State: "unreported"}, nil
	}
	reportedAt := obs.ReportedAt.Time
	// The summary shows no peers.
	if obs.Wireguard == nil {
		return NodeNetworkSummary{State: "unreported", ReportedAt: &reportedAt}, nil
	}
	state := "current"
	if now.Sub(reportedAt) > 90*time.Second {
		state = "stale"
	}
	return NodeNetworkSummary{State: state, Interface: obs.Wireguard.Interface, Addresses: obs.Wireguard.Addresses, ReportedAt: &reportedAt}, nil
}
