// Package tunneldoc is the document of a node's tunnel: station-controller
// (astribot/station/network) writes it and station-gateway reconciles it. It
// is a module of its own, of the standard library alone, so that the gateway
// takes none of the controller's dependencies.
package tunneldoc

import (
	"encoding/base64"
	"net/netip"
)

// DocumentLevel is the level of NodeConfig as it is written here, which a
// gateway built with it understands together with every level before. A
// gateway refuses a field it does not know, so the commit that gives
// NodeConfig a field raises this and the gate of stage controller in
// apps/rlark/astribot/release/stages.yaml together, and the gateways are
// rolled out before the controller that writes the field.
const DocumentLevel = 4

// NodeConfig is the document station-gateway reconciles.
type NodeConfig struct {
	Interface    string        `json:"interface"`
	Address      string        `json:"address"`
	ListenPort   int           `json:"listenPort"`
	MTU          int           `json:"mtu"`
	Peers        []Peer        `json:"peers"`
	Routes       []string      `json:"routes"`
	UplinkRoutes []UplinkRoute `json:"uplinkRoutes,omitempty"`
	// Names are the lines station-gateway keeps in the node's /etc/hosts: with
	// none, it keeps none.
	Names []HostName `json:"names,omitempty"`
	// DNS are the name servers station-gateway keeps in the node's
	// /etc/rlark/station/resolv.conf, which the kubelet gives to pods; with
	// none, it keeps the machine's own there.
	DNS []string `json:"dns,omitempty"`
	// Discovery is set on the hubs of a site that declares it.
	Discovery *Discovery `json:"discovery,omitempty"`
	// Forwards are the networks beyond this node it carries the tunnel's
	// traffic on to, each for the members it advertises them to.
	Forwards []Forward `json:"forwards,omitempty"`
}

// Forward is what station-gateway lets through the node to Destination: the
// packets that come in from the tunnel from one of Sources, which leave from
// the node's own address on Destination's network, and their answers.
type Forward struct {
	Destination string `json:"destination"`
	// Sources are the tunnel addresses of the members of the sites the
	// prefix is advertised to, lowest first.
	Sources []string `json:"sources"`
}

type HostName struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

type Peer struct {
	PublicKey        string   `json:"publicKey"`
	Endpoint         string   `json:"endpoint,omitempty"`
	AllowedIPs       []string `json:"allowedIPs"`
	KeepaliveSeconds int      `json:"keepaliveSeconds,omitempty"`
}

type UplinkRoute struct {
	Destination string `json:"destination"`
	Gateway     string `json:"gateway"`
}

// Discovery is what a hub looks for on its site's own network, and what it
// lets the management plane reach there. Two sites may use the same prefix;
// a connection is to an address of one hub's site, not to a prefix. The
// fields are in the order of their JSON names, which the document's hash
// (NetworkEnrollment configHash) has always been taken over.
type Discovery struct {
	// HostKeys are the fingerprints of the ED25519 host keys of machines that
	// have not joined, looked for at Ports. A host that shows one is reported;
	// no host is asked to authenticate anybody. IncludeUnclassified reports a
	// host that shows any key, at Ports and SSHPorts.
	HostKeys            []string `json:"hostKeys"`
	IncludeUnclassified bool     `json:"includeUnclassified"`
	// IntervalSeconds is read by no gateway: a scan runs when it is asked for.
	// It stays because hubs keep documents that carry it and a gateway refuses a
	// field it does not know, and because a release stops when a document it did
	// not mean to change has another hash (its documents-unchanged check).
	IntervalSeconds int   `json:"intervalSeconds"`
	Ports           []int `json:"ports"`
	// Ranges are the IPv4 prefixes to look in besides the networks the hub
	// is attached to.
	Ranges []string `json:"ranges"`
	// RelayPort is where the hub relays connections to Ports of Ranges and
	// of the networks it is attached to, RelayFrom the one tunnel address it
	// relays for: that of the node the management plane's
	// station-controller dials from.
	RelayFrom  string `json:"relayFrom"`
	RelayPort  int    `json:"relayPort"`
	RelayToken string `json:"relayToken,omitempty"`
	SSHPorts   []int  `json:"sshPorts,omitempty"`
}

// ParseRange reads one of a Discovery's Ranges as its network: an IPv4 prefix of /22 or smaller.
func ParseRange(text string) (network netip.Prefix, ok bool) {
	prefix, err := netip.ParsePrefix(text)
	return prefix.Masked(), err == nil && prefix.Addr().Is4() && prefix.Bits() >= 22
}

// ValidRelayToken is whether a RelayToken is 32 bytes in canonical base64.
func ValidRelayToken(token string) bool {
	decoded, err := base64.StdEncoding.DecodeString(token)
	return err == nil && len(decoded) == 32 && base64.StdEncoding.EncodeToString(decoded) == token
}
