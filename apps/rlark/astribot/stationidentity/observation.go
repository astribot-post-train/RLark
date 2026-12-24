package stationidentity

import (
	"encoding/base64"
	"errors"
	"net"
	"regexp"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// ObservationRequest is a report as a node's station-agent sends it.
type ObservationRequest struct {
	ClusterID   string      `json:"cluster_id"`
	Observation Observation `json:"observation"`
}

// Observation is one report of a node's station-agent.
type Observation struct {
	BootTime  *time.Time              `json:"bootTime,omitempty"`
	Wireguard *WireguardObservation   `json:"wireguard,omitempty"`
	Probes    []v1alpha1.StationProbe `json:"probes,omitempty"`
	// Gateway is what the node's station-gateway states of itself in its
	// observation file (none while it is not reconciling), Agent the
	// station-agent that sends the report.
	Gateway *v1alpha1.GatewayProgram `json:"gateway,omitempty"`
	Agent   v1alpha1.AgentProgram    `json:"agent"`
}

var programDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Validate checks a report as Station API takes it.
func (o Observation) Validate(now time.Time) error {
	if len(o.Probes) > 256 {
		return errors.New("observation exceeds limits")
	}
	for _, probe := range o.Probes {
		if err := validateProbe(probe); err != nil {
			return err
		}
	}
	if o.Wireguard != nil {
		if err := o.Wireguard.Validate(now); err != nil {
			return err
		}
	}
	if o.Gateway != nil && (o.Gateway.DocumentLevel < 1 || !programDigestPattern.MatchString(o.Gateway.Digest)) {
		return errors.New("invalid gateway program")
	}
	if !programDigestPattern.MatchString(o.Agent.Digest) {
		return errors.New("invalid agent program")
	}
	return nil
}

// PeerProbeBudget bounds a round of a node's peer probes, and the response time Station API takes from one.
const PeerProbeBudget = 3 * time.Second

func validateProbe(probe v1alpha1.StationProbe) error {
	named := probe.Target != "" && len(probe.Target) <= 256 && len(probe.Via) <= 256
	if !named || !within(probe.RTTMillis, 600000) {
		return errors.New("invalid probe")
	}
	answeredUnconnected := probe.ResponseMicros != nil && !probe.OK
	if answeredUnconnected || !within(probe.ResponseMicros, PeerProbeBudget.Microseconds()) {
		return errors.New("invalid Station peer response duration")
	}
	return nil
}

// within says a reported duration, if there is one, is from 0 to limit.
func within(duration *int64, limit int64) bool {
	return duration == nil || (*duration >= 0 && *duration <= limit)
}

// WireguardObservationPeers is ten times what a hub of a hundred leaves reports.
const WireguardObservationPeers = 1024

// WireguardObservation is what a node reports of its tunnel. It tells its
// peers by public key and names none: the name a peer is stored under is the
// member the server finds enrolled with that key.
type WireguardObservation struct {
	Interface string          `json:"interface"`
	PublicKey string          `json:"publicKey,omitempty"`
	Addresses []string        `json:"addresses,omitempty"`
	Peers     []WireguardPeer `json:"peers,omitempty"`
}

// WireguardPeer is a peer of a node's tunnel, as the node reports it.
type WireguardPeer struct {
	PublicKey string `json:"publicKey"`
	WireguardTraffic
}

// WireguardTraffic is what a peer of a node's tunnel has seen, as reported and as stored.
type WireguardTraffic struct {
	LatestHandshake *time.Time `json:"latestHandshake,omitempty"`
	ReceivedBytes   int64      `json:"receivedBytes,omitempty"`
	SentBytes       int64      `json:"sentBytes,omitempty"`
}

// Validate checks what a node, or its gateway, says of its tunnel. A handshake carries the node's clock, which may run
// ahead of the server's; one further ahead than a minute is not a time the node observed.
func (o *WireguardObservation) Validate(now time.Time) error {
	named := o.Interface != "" && len(o.Interface) <= 15
	if !named || len(o.Addresses) > 16 || len(o.Peers) > WireguardObservationPeers {
		return errors.New("invalid WireGuard observation")
	}
	if o.PublicKey != "" {
		key, valid := WireguardKey(o.PublicKey)
		if !valid || base64.StdEncoding.EncodeToString(key) != o.PublicKey {
			return errors.New("invalid WireGuard public key")
		}
	}
	addresses := make(map[string]struct{}, len(o.Addresses))
	for _, address := range o.Addresses {
		if _, _, err := net.ParseCIDR(address); err != nil || len(address) > 64 {
			return errors.New("invalid WireGuard address")
		}
		if _, exists := addresses[address]; exists {
			return errors.New("duplicate WireGuard address")
		}
		addresses[address] = struct{}{}
	}
	peers := make(map[string]struct{}, len(o.Peers))
	for _, peer := range o.Peers {
		_, repeated := peers[peer.PublicKey]
		_, validKey := WireguardKey(peer.PublicKey)
		ahead := peer.LatestHandshake != nil && peer.LatestHandshake.After(now.Add(time.Minute))
		if repeated || !validKey || ahead || peer.ReceivedBytes < 0 || peer.SentBytes < 0 {
			return errors.New("invalid WireGuard peer observation")
		}
		peers[peer.PublicKey] = struct{}{}
	}
	return nil
}

// WireguardKey decodes a WireGuard key and says whether text is one.
func WireguardKey(text string) (key []byte, valid bool) {
	key, err := base64.StdEncoding.DecodeString(text)
	return key, err == nil && len(key) == 32
}
