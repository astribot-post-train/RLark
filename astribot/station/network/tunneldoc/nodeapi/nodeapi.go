// Package nodeapi is what a machine and Station API (apps/rlark/astribot/stationapi) say to each other without a Pod:
// the redeemed code of a machine that is no node yet, and what a node's station-gateway tells under its WireGuard key.
// Station API refuses a field it does not know, so one that serves a new field is rolled out before what sends it.
package nodeapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"time"
)

// ProofLabel begins what a node's proof of its key is an HMAC of; the
// challenge follows it.
const ProofLabel = "rlark station network document v1"

// Prove is the proof the holder of a key makes for a challenge: shared is the
// X25519 secret of the node's key and the server's.
func Prove(shared, challenge []byte) []byte {
	mac := hmac.New(sha256.New, shared)
	mac.Write([]byte(ProofLabel))
	mac.Write(challenge)
	return mac.Sum(nil)
}

// KeyProof is in every request. The first one without a proof is answered
// with a Challenge.
type KeyProof struct {
	PublicKey string `json:"public_key"`
	Challenge string `json:"challenge,omitempty"`
	Proof     string `json:"proof,omitempty"`
}

// SetKeyProof sets the proof of a request that embeds it.
func (p *KeyProof) SetKeyProof(proof KeyProof) { *p = proof }

// Challenge is the answer to a request that does not prove its key.
type Challenge struct {
	Challenge []byte `json:"challenge"`
	ServerKey []byte `json:"server_key"`
}

// Document is the node's tunnel document (tunneldoc.NodeConfig) and the sha256 of it.
type Document struct {
	Config     json.RawMessage `json:"config"`
	ConfigHash string          `json:"config_hash"`
}

// PointerFile, beside the tunnel service's configuration, holds a Pointer: the
// installer lays it on a new machine, the keeper on every machine its pod runs on.
const PointerFile = "station-api.json"

// Pointer is Station API's address and the file beside this one with its CA.
type Pointer struct {
	URL string `json:"url"`
	CA  string `json:"ca"`
}

// KeyWindow is how long a new node's key takes to reach its peers.
// station-controller recomputes every peer's document as soon as the
// SiteNetwork or an admission changes; an enrolled peer's station-agent asks
// for its document every 30 s, with a request timeout of 10 s; its
// station-gateway applies the document it has every 10 s. Twice each, so that
// one missed round is not a failure.
const KeyWindow = 2*(30+10)*time.Second + 2*10*time.Second

// HandshakeAge is how long after its last handshake a peer still counts as
// answering: a live session's is at most two minutes old, and a node whose
// handshakes fail gives up the old session after three.
const HandshakeAge = 3 * time.Minute

// MaxLinkActions is how many of its last actions a Link keeps.
const MaxLinkActions = 10

// Link is the record a node keeps of its tunnel: the state since when, the
// uplink it was last reached through, the steps taken in this outage, the
// restart asked for last, and the last actions. Times are Unix seconds of the
// node's clock.
type Link struct {
	State string `json:"state"`
	// RLarkLost is whether Station API has stopped answering the node.
	RLarkLost bool   `json:"rlarkLost,omitempty"`
	Since     int64  `json:"since"`
	Uplink    string `json:"uplink,omitempty"`
	// RestartOwner is what restarts the machine when its tunnel stays down
	// ("": a person), kept here so RLark knows it before an outage.
	RestartOwner string       `json:"restartOwner,omitempty"`
	Done         []string     `json:"done,omitempty"`
	Restarts     int          `json:"restarts"`
	Restart      *LinkRestart `json:"restart,omitempty"`
	Actions      []LinkAction `json:"actions"`
}

// LinkReport gives Station API the node's Link.
type LinkReport struct {
	KeyProof
	Link Link `json:"link"`
}

type LinkRestart struct {
	ID  int    `json:"id"`
	At  int64  `json:"at"`
	Why string `json:"why"`
}

type LinkAction struct {
	At     int64  `json:"at"`
	Step   string `json:"step"`
	Result string `json:"result"`
}

// PropagationRequest asks how far the node's key has come to the peers it
// dials. State is what the last answer gave: only Station API reads it, so
// the node holds it as raw JSON and sends it back as it came.
type PropagationRequest[State any] struct {
	KeyProof
	State State `json:"state,omitempty"`
	// Handshakes are the node's own last handshakes, by the peer's key.
	Handshakes map[string]time.Time `json:"handshakes"`
}

// PropagationAnswer says where the wait for the peers stands; Failure is why
// it will not end.
type PropagationAnswer[State any] struct {
	State   State  `json:"state"`
	Message string `json:"message"`
	Failure string `json:"failure,omitempty"`
}

// GatewayIdentity is the file station-gateway publishes its public key in, for
// station-agent to enroll.
type GatewayIdentity struct {
	PublicKey string `json:"publicKey"`
}

// GatewayObservation is the file station-gateway leaves for station-agent to
// report: what it sees of the interface, and what program it is.
type GatewayObservation struct {
	ObservedAt time.Time       `json:"observedAt"`
	Gateway    *GatewayProgram `json:"gateway"`
	WireguardObservation
}

// WireguardObservation is what a node reports of its tunnel. It tells its peers
// by public key and names none: the name a peer is stored under is the member
// the server finds enrolled with that key.
type WireguardObservation struct {
	Interface string          `json:"interface"`
	PublicKey string          `json:"publicKey,omitempty"`
	Addresses []string        `json:"addresses,omitempty"`
	Peers     []WireguardPeer `json:"peers,omitempty"`
}

// GatewayProgram is what a station-gateway states of itself. It is part of the
// NetworkEnrollment CRD (v1alpha1.NodeObservation), which the markers are for.
type GatewayProgram struct {
	// DocumentLevel is the newest configuration document the program
	// understands; it understands every one before it.
	// +kubebuilder:validation:Minimum=1
	DocumentLevel int32 `json:"documentLevel"`
	// Digest is the sha256 of the program's file.
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{64}$`
	Digest string `json:"digest"`
}

// WireguardPeer is what a node knows of one peer of its tunnel, in the
// observation the gateway leaves for station-agent to report.
type WireguardPeer struct {
	PublicKey string `json:"publicKey"`
	WireguardTraffic
}

// WireguardTraffic tells of a peer that has dropped off whether a session
// formed and whether anything still arrives. Station API stores it as it is.
type WireguardTraffic struct {
	LatestHandshake *time.Time `json:"latestHandshake,omitempty"`
	ReceivedBytes   int64      `json:"receivedBytes,omitempty"`
	SentBytes       int64      `json:"sentBytes,omitempty"`
}

// TunnelStatus is what station-gateway --status prints; a node's join and
// control-plane-preflight.sh read it.
type TunnelStatus struct {
	Interface string       `json:"interface"`
	PublicKey string       `json:"publicKey"`
	Peers     []PeerStatus `json:"peers"`
}

type PeerStatus struct {
	PublicKey     string     `json:"publicKey"`
	LastHandshake *time.Time `json:"lastHandshake"`
	ReceiveBytes  int64      `json:"receiveBytes"`
	TransmitBytes int64      `json:"transmitBytes"`
}

// MaxHosts is how many hosts one report of a discovery scan holds.
const MaxHosts = 256

// Host is a host a hub saw show a host key: one it looks for (the factory's
// of a machine that has not joined, or the one a machine's entry device was
// given when it joined), or any when the scan includes unclassified hosts.
// Nothing but its key was asked of it.
type Host struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	// MAC is the host's hardware address: what stays when its lease changes.
	// Empty for a host behind a router (a declared range the hub is not on).
	MAC              string `json:"mac"`
	HostKey          string `json:"host_key"`
	HostKeyAlgorithm string `json:"host_key_algorithm,omitempty"`
	Banner           string `json:"ssh_banner,omitempty"`
	Unclassified     bool   `json:"unclassified,omitempty"`
}

// DiscoveryScan is a scan of its site's networks a hub is asked for.
type DiscoveryScan struct {
	ID       string    `json:"id"`
	Deadline time.Time `json:"deadline"`
}

// DiscoveryReport is one part of what a scan found, or that it failed.
type DiscoveryReport struct {
	KeyProof
	Hosts  []Host `json:"hosts,omitzero"`
	ScanID string `json:"scan_id"`
	Final  bool   `json:"final,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}
