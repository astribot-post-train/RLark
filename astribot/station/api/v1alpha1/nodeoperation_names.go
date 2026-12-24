package v1alpha1

import (
	"crypto/sha256"
	"encoding/hex"
)

const (
	// MachineLabel is on the NodeOperation that joins a Machine, and on the
	// Server NodeJoin the Gateway makes for it, and names the Machine.
	MachineLabel = "station.rlark.io/machine"
	// MachineGenerationAnnotation is, on that NodeOperation, the generation of
	// the Machine it was made for: a request made anew gets a new operation.
	MachineGenerationAnnotation = "station.rlark.io/machine-generation"
	// PowerOffAnnotation is, on a removal, what its PowerOff stage found.
	PowerOffAnnotation = "station.rlark.io/power-off"
	// RejoinRequestPrefix marks the request ID of a Join that brings a joined
	// robot back under the node and the tunnel identity it already has.
	RejoinRequestPrefix = "rejoin-"
)

// RejoinOperationName is the name of the NodeOperation of a node's rejoin: the Gateway answers a request with it
// before station-controller has made the operation.
func RejoinOperationName(nodeName, requestID string) string {
	digest := sha256.Sum256([]byte(nodeName + "\x00" + requestID))
	return "join-" + RejoinRequestPrefix + hex.EncodeToString(digest[:8])
}
