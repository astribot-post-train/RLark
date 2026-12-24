package stationapi

import (
	"context"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"k8s.io/client-go/dynamic"
)

// NodeNetworkSummaryReader answers what the Gateway shows of a node's network.
type NodeNetworkSummaryReader struct {
	Registry ClusterRegistry
	Client   dynamic.Interface
	Now      func() time.Time
}

// Read answers from the report of the Node that is in the cluster now.
func (s *NodeNetworkSummaryReader) Read(
	ctx context.Context, clusterID, nodeName string,
) (none stationidentity.NodeNetworkSummary, err error) {
	reader, err := s.Registry.Reader(ctx, clusterID)
	if err != nil {
		return none, err
	}
	nodeUID, err := reader.CurrentNodeUID(ctx, nodeName)
	if err != nil {
		return none, err
	}
	namespace, err := agentNamespace(ctx, s.Client, clusterID)
	if err != nil {
		return none, err
	}
	enrollments := s.Client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	return stationidentity.ReadNodeNetwork(ctx, enrollments, nodeName, nodeUID, s.Now())
}
