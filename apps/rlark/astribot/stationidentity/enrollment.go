package stationidentity

import (
	"encoding/json"
	"errors"
	"net"
)

// NetworkEnrollmentRequest is what a node reports to join the site network. Its private key never leaves the node, and
// the public one is no credential: the request is the node's by its verified Pod token.
type NetworkEnrollmentRequest struct {
	ClusterID string   `json:"cluster_id"`
	PublicKey string   `json:"public_key"`
	Addresses []string `json:"addresses"`
}

// The states of a NetworkEnrollmentAnswer.
const (
	EnrollmentPending  = "pending"
	EnrollmentEnrolled = "enrolled"
	EnrollmentRejected = "rejected"
)

// NetworkEnrollmentAnswer is station-controller's current answer. Config, which an enrolled node has, is the exact
// document station-gateway reconciles (a Hub's with its relay token). ConfigHash is its SHA-256: a station-agent of an
// earlier image stores no document that comes without it.
type NetworkEnrollmentAnswer struct {
	State      string          `json:"state"`
	Config     json.RawMessage `json:"config,omitempty"`
	ConfigHash string          `json:"config_hash,omitempty"`
}

func (r NetworkEnrollmentRequest) Validate() error {
	if _, valid := WireguardKey(r.PublicKey); !valid {
		return errors.New("public_key must be a WireGuard public key")
	}
	if len(r.Addresses) > 8 {
		return errors.New("too many addresses")
	}
	for _, address := range r.Addresses {
		if !IsIPv4(address) {
			return errors.New("addresses must be IPv4 addresses")
		}
	}
	return nil
}

func IsIPv4(address string) bool {
	return net.ParseIP(address).To4() != nil
}
