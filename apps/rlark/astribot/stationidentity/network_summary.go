package stationidentity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

// NodeNetworkSummary contains only the interface and addresses needed by a
// node listing. It does not expose Station records or peer details.
type NodeNetworkSummary struct {
	State      string     `json:"state"`
	Interface  string     `json:"interface,omitempty"`
	Addresses  []string   `json:"addresses,omitempty"`
	ReportedAt *time.Time `json:"reportedAt,omitempty"`
}

type NodeNetworkSummaryReader struct {
	Registry   ClusterRegistry
	Client     dynamic.Interface
	Namespaces ObservationNamespaceResolver
	Now        func() time.Time
}

// Read answers from the report of the Node that is in the cluster now: a
// record of another Node UID, or of a removed node, is no report of it.
func (s *NodeNetworkSummaryReader) Read(ctx context.Context, clusterID, nodeName string) (NodeNetworkSummary, error) {
	reader, err := s.Registry.Reader(ctx, clusterID)
	if err != nil {
		return NodeNetworkSummary{}, err
	}
	nodeUID, err := reader.CurrentNodeUID(ctx, nodeName)
	if err != nil {
		return NodeNetworkSummary{}, err
	}
	namespace, err := s.Namespaces.ResolveObservationNamespace(ctx, clusterID)
	if err != nil {
		return NodeNetworkSummary{}, err
	}
	enrollment, err := s.Client.Resource(NetworkEnrollmentGVR).Namespace(namespace).Get(ctx, nodeName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return NodeNetworkSummary{State: "unreported"}, nil
	}
	if err != nil {
		return NodeNetworkSummary{}, fmt.Errorf("read NetworkEnrollment: %w", err)
	}
	return SummaryOf(enrollment, nodeUID, clock(s.Now))
}

// SummaryOf is the summary of a node's record, of the Node of this UID.
func SummaryOf(object *unstructured.Unstructured, nodeUID string, now time.Time) (NodeNetworkSummary, error) {
	enrollment := typed[v1alpha1.NetworkEnrollment](object.Object)
	obs := enrollment.Status.Observation
	if enrollment.Spec.Retired || enrollment.Spec.NodeUID != nodeUID || obs == nil || obs.NodeUID != nodeUID {
		return NodeNetworkSummary{State: "unreported"}, nil
	}
	if obs.ReportedAt.IsZero() {
		return NodeNetworkSummary{}, errors.New("invalid observation receipt time")
	}
	reportedAt := obs.ReportedAt.Time
	// The summary shows no peers.
	if obs.Wireguard == nil || obs.Wireguard.Interface == "" {
		return NodeNetworkSummary{State: "unreported", ReportedAt: &reportedAt}, nil
	}
	state := "current"
	if now.Sub(reportedAt) > 90*time.Second {
		state = "stale"
	}
	return NodeNetworkSummary{State: state, Interface: obs.Wireguard.Interface, Addresses: obs.Wireguard.Addresses, ReportedAt: &reportedAt}, nil
}
