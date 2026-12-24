package v1alpha1

import "github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"

// NodeOperationName is the name of the NodeOperation of a request within its cluster.
func NodeOperationName(clusterID, requestID string) string {
	return "node-op-" + digest.Hex([]byte(clusterID + "\x00" + requestID))[:32]
}

// RejoinRequestPrefix marks the request ID of a Join that brings a joined
// robot back under the node and the tunnel identity it already has.
const RejoinRequestPrefix = "rejoin-"

// RejoinOperationName is the name of the NodeOperation of a node's rejoin: the Gateway answers a request with it
// before station-controller has made the operation.
func RejoinOperationName(nodeName, requestID string) string {
	return "join-" + RejoinRequestPrefix + digest.Hex([]byte(nodeName + "\x00" + requestID))[:16]
}
