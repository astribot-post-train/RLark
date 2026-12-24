package stationidentity

import (
	"encoding/base64"
	"errors"
	"net"
	"regexp"
	"time"
)

// Observation is one report of a node's station-agent.
type Observation struct {
	BootTime  *time.Time            `json:"bootTime,omitempty"`
	Wireguard *wireguardObservation `json:"wireguard,omitempty"`
	Probes    []Probe               `json:"probes,omitempty"`
	// Gateway is what the node's station-gateway states of itself in its
	// observation file (none while it is not reconciling), Agent the
	// station-agent that sends the report.
	Gateway *GatewayProgram `json:"gateway,omitempty"`
	Agent   AgentProgram    `json:"agent"`
}

// GatewayProgram is a station-gateway by the sha256 of its file and the
// newest configuration document it understands.
type GatewayProgram struct {
	DocumentLevel int32  `json:"documentLevel"`
	Digest        string `json:"digest"`
}

type AgentProgram struct {
	Digest string `json:"digest"`
}

var programDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type Probe struct {
	Target         string `json:"target"`
	Via            string `json:"via,omitempty"`
	OK             bool   `json:"ok"`
	RTTMillis      *int64 `json:"rttMs,omitempty"` // The duration of the TCP setup.
	ResponseMicros *int64 `json:"responseUs,omitempty"`
}

func validateObservation(o Observation, now time.Time) error {
	if len(o.Probes) > 256 {
		return errors.New("observation exceeds limits")
	}
	for _, probe := range o.Probes {
		if probe.Target == "" || len(probe.Target) > 256 || len(probe.Via) > 256 || !within(probe.RTTMillis, 600000) {
			return errors.New("invalid probe")
		}
		if probe.ResponseMicros != nil && !probe.OK || !within(probe.ResponseMicros, stationPeerProbeBudget.Microseconds()) {
			return errors.New("invalid Station peer response duration")
		}
	}
	if o.Wireguard != nil {
		if err := o.Wireguard.validate(now); err != nil {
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

// within says a reported duration, if there is one, is from 0 to limit.
func within(duration *int64, limit int64) bool {
	return duration == nil || *duration >= 0 && *duration <= limit
}

// wireguardObservationPeers is ten times what a hub of a hundred leaves reports.
const wireguardObservationPeers = 1024

// wireguardObservation is what a node reports of its tunnel. It tells its
// peers by public key and names none: the name a peer is stored under is the
// member the server finds enrolled with that key.
type wireguardObservation struct {
	Interface string          `json:"interface"`
	PublicKey string          `json:"publicKey,omitempty"`
	Addresses []string        `json:"addresses,omitempty"`
	Peers     []wireguardPeer `json:"peers,omitempty"`
}

type wireguardPeer struct {
	PublicKey string `json:"publicKey"`
	wireguardTraffic
}

// wireguardTraffic is what a peer of a node's tunnel has seen, as reported and as stored.
type wireguardTraffic struct {
	LatestHandshake *time.Time `json:"latestHandshake,omitempty"`
	ReceivedBytes   int64      `json:"receivedBytes,omitempty"`
	SentBytes       int64      `json:"sentBytes,omitempty"`
}

// validate checks what a node, or its gateway, says of its tunnel. A handshake carries
// the node's clock, which may run ahead of the server's; one further ahead
// than a minute is not a time the node observed.
func (o *wireguardObservation) validate(now time.Time) error {
	named := o.Interface != "" && len(o.Interface) <= 15
	if !named || len(o.Addresses) > 16 || len(o.Peers) > wireguardObservationPeers {
		return errors.New("invalid WireGuard observation")
	}
	if o.PublicKey != "" {
		key, valid := wireguardKey(o.PublicKey)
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
		_, validKey := wireguardKey(peer.PublicKey)
		ahead := peer.LatestHandshake != nil && peer.LatestHandshake.After(now.Add(time.Minute))
		if repeated || !validKey || ahead || peer.ReceivedBytes < 0 || peer.SentBytes < 0 {
			return errors.New("invalid WireGuard peer observation")
		}
		peers[peer.PublicKey] = struct{}{}
	}
	return nil
}

// wireguardKey decodes a WireGuard key and says whether text is one.
func wireguardKey(text string) (key []byte, valid bool) {
	key, err := base64.StdEncoding.DecodeString(text)
	return key, err == nil && len(key) == 32
}
