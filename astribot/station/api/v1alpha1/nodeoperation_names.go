package v1alpha1

import (
	"crypto/sha256"
	"encoding/hex"
)

// RejoinRequestPrefix marks the request ID of a Join that brings a joined
// robot back under the node and the tunnel identity it already has.
const RejoinRequestPrefix = "rejoin-"

// RejoinOperationName is the name of the NodeOperation of a node's rejoin: the Gateway answers a request with it
// before station-controller has made the operation.
func RejoinOperationName(nodeName, requestID string) string {
	digest := sha256.Sum256([]byte(nodeName + "\x00" + requestID))
	return "join-" + RejoinRequestPrefix + hex.EncodeToString(digest[:8])
}
