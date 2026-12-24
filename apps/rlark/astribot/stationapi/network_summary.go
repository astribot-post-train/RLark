package stationapi

import (
	"context"
	"fmt"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
)

// NodeNetworkSummaryReader answers what the Gateway shows of a node's network.
type NodeNetworkSummaryReader struct {
	Registry   ClusterRegistry
	Client     dynamic.Interface
	Namespaces ObservationNamespaceResolver
	Now        func() time.Time
}

// Read answers from the report of the Node that is in the cluster now: a record of another Node UID, or of a removed
// node, is no report of it.
func (s *NodeNetworkSummaryReader) Read(ctx context.Context, clusterID, nodeName string) (stationidentity.NodeNetworkSummary, error) {
	reader, err := s.Registry.Reader(ctx, clusterID)
	if err != nil {
		return stationidentity.NodeNetworkSummary{}, err
	}
	nodeUID, err := reader.CurrentNodeUID(ctx, nodeName)
	if err != nil {
		return stationidentity.NodeNetworkSummary{}, err
	}
	namespace, err := s.Namespaces.ResolveObservationNamespace(ctx, clusterID)
	if err != nil {
		return stationidentity.NodeNetworkSummary{}, err
	}
	enrollment, err := typedobject.Get[v1alpha1.NetworkEnrollment](ctx, s.Client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace), nodeName)
	if apierrors.IsNotFound(err) {
		return stationidentity.NodeNetworkSummary{State: "unreported"}, nil
	}
	if err != nil {
		return stationidentity.NodeNetworkSummary{}, fmt.Errorf("read NetworkEnrollment: %w", err)
	}
	return stationidentity.SummaryOf(&enrollment, nodeUID, s.Now()), nil
}
