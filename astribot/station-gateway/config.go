package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// documentLevel is the newest document this program understands (and every
// one before it). parse refuses unknown fields, so a commit that adds a field
// raises this by one; a controller writing it rolls out once every gateway
// reports this level (stage controller in apps/rlark/astribot/release).
const documentLevel = 4

type config struct {
	Interface    string        `json:"interface"`
	NodeUID      string        `json:"nodeUID,omitempty"`
	PublicKey    string        `json:"publicKey,omitempty"`
	Address      string        `json:"address"`
	ListenPort   int           `json:"listenPort"`
	MTU          int           `json:"mtu"`
	Peers        []peer        `json:"peers"`
	Routes       []string      `json:"routes"`
	UplinkRoutes []uplinkRoute `json:"uplinkRoutes"`
	Names        []hostName    `json:"names"`
	DNS          []string      `json:"dns"`
	Discovery    *discovery    `json:"discovery"`
	Forwards     []forward     `json:"forwards"`
}
type hostName struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}
type uplinkRoute struct {
	Destination string `json:"destination"`
	Gateway     string `json:"gateway"`
}
type peer struct {
	PublicKey        string   `json:"publicKey"`
	NodeUID          string   `json:"nodeUID,omitempty"`
	Endpoint         string   `json:"endpoint"`
	AllowedIPs       []string `json:"allowedIPs"`
	KeepaliveSeconds int      `json:"keepaliveSeconds"`
}
type desired struct {
	config
	address *netlink.Addr
	peers   []wgtypes.PeerConfig
	routes  []*net.IPNet
}

func parse(data []byte) (*desired, error) {
	var c config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("configuration must contain exactly one JSON object")
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	addr, err := netlink.ParseAddr(c.Address)
	if err != nil {
		return nil, fmt.Errorf("address: %w", err)
	}
	d := &desired{config: c, address: addr}
	if d.peers, err = peerConfigs(c.Peers); err != nil {
		return nil, err
	}
	for _, s := range c.Routes {
		_, n, e := net.ParseCIDR(s)
		if e != nil {
			return nil, fmt.Errorf("route: %w", e)
		}
		if n.String() == "0.0.0.0/0" || n.String() == "::/0" {
			return nil, errors.New("default routes are forbidden")
		}
		d.routes = append(d.routes, n)
	}
	return d, nil
}

// validate checks the fields of the document that parse does not turn into
// kernel values.
func (c *config) validate() error {
	if c.Interface == "" || len(c.Interface) > 15 || strings.ContainsAny(c.Interface, "/ \t\n") {
		return errors.New("invalid interface name")
	}
	if c.ListenPort < 0 || c.ListenPort > 65535 || c.MTU < 576 || c.MTU > 9000 {
		return errors.New("invalid listen port or MTU")
	}
	if c.Discovery != nil {
		if c.Discovery.RelayToken != "" && !c.Discovery.validRelayToken() {
			return errors.New("invalid discovery relay token")
		}
		if len(c.Discovery.SSHPorts) > 4 {
			return errors.New("at most four unclassified SSH ports are allowed")
		}
		for i, port := range c.Discovery.SSHPorts {
			if port < 1 || port > 65535 || slices.Contains(c.Discovery.SSHPorts[:i], port) {
				return errors.New("invalid or duplicate unclassified SSH port")
			}
		}
	}
	if strings.ContainsAny(c.NodeUID+c.PublicKey, " \t\r\n\x00") || len(c.NodeUID) > 128 {
		return errors.New("invalid node ownership metadata")
	}
	if c.PublicKey != "" {
		if _, err := wgtypes.ParseKey(c.PublicKey); err != nil {
			return errors.New("invalid interface public key")
		}
	}
	for _, route := range c.UplinkRoutes {
		ip, dst, e := net.ParseCIDR(route.Destination)
		if e != nil || ip.To4() == nil || dst.String() != ip.String()+"/32" || net.ParseIP(route.Gateway).To4() == nil {
			return errors.New("uplink route requires an IPv4 /32 destination and gateway")
		}
	}
	for _, name := range c.Names {
		if net.ParseIP(name.Address) == nil || name.Name == "" || strings.ContainsAny(name.Name, " \t\n#") {
			return errors.New("a name requires a host name and an address")
		}
	}
	for _, server := range c.DNS {
		if net.ParseIP(server) == nil {
			return errors.New("a name server is an address")
		}
	}
	for _, f := range c.Forwards {
		destination, err := netip.ParsePrefix(f.Destination)
		if err != nil || !destination.Addr().Is4() || destination.Bits() == 0 || len(f.Sources) == 0 {
			return errors.New("a forward requires a non-default IPv4 destination prefix and sources")
		}
		for _, source := range f.Sources {
			if address, err := netip.ParseAddr(source); err != nil || !address.Is4() {
				return errors.New("a forward's sources are IPv4 addresses")
			}
		}
	}
	return nil
}

// peerConfigs turns the document's peers into the kernel's, refusing a key or
// an allowed prefix that two peers share.
func peerConfigs(peers []peer) ([]wgtypes.PeerConfig, error) {
	var configs []wgtypes.PeerConfig
	seen := map[string]bool{}
	prefixes := map[string]bool{}
	for _, p := range peers {
		if strings.ContainsAny(p.NodeUID, " \t\r\n\x00") || len(p.NodeUID) > 128 {
			return nil, errors.New("invalid peer node UID")
		}
		key, e := wgtypes.ParseKey(p.PublicKey)
		if e != nil {
			return nil, fmt.Errorf("peer public key: %w", e)
		}
		if seen[key.String()] {
			return nil, errors.New("duplicate peer key")
		}
		seen[key.String()] = true
		if p.KeepaliveSeconds < 0 || p.KeepaliveSeconds > 3600 {
			return nil, errors.New("invalid keepalive")
		}
		pc := wgtypes.PeerConfig{PublicKey: key, ReplaceAllowedIPs: true}
		if p.Endpoint != "" {
			pc.Endpoint, e = net.ResolveUDPAddr("udp", p.Endpoint)
			if e != nil {
				return nil, fmt.Errorf("endpoint: %w", e)
			}
		}
		keep := time.Duration(p.KeepaliveSeconds) * time.Second
		pc.PersistentKeepaliveInterval = &keep
		for _, s := range p.AllowedIPs {
			_, n, e := net.ParseCIDR(s)
			if e != nil {
				return nil, fmt.Errorf("allowed IP: %w", e)
			}
			if prefixes[n.String()] {
				return nil, fmt.Errorf("duplicate allowed prefix %s", n)
			}
			prefixes[n.String()] = true
			pc.AllowedIPs = append(pc.AllowedIPs, *n)
		}
		if len(pc.AllowedIPs) == 0 {
			return nil, errors.New("peer requires allowed IPs")
		}
		configs = append(configs, pc)
	}
	return configs, nil
}

// sources are the places a node's configuration can come from, in order of
// preference. A pod's gateway has no static file.
type sources struct {
	// computed is written by the station-agent container from Station API's
	// answer to this node's enrollment.
	computed string
	// lastApplied is this node's copy of the last computed document it
	// reconciled, kept beside the private key so that a restart with Station
	// API unreachable brings the same tunnel back.
	lastApplied string
	// static is the installer's file on a machine whose service this is. It
	// bootstraps a node that cannot reach Station API without the tunnel.
	static string
}

// passedOver is what read last said of an unusable document. Only the passes of the tunnel read more than once.
var passedOver string

// read returns the first document that exists and parses, and its origin.
func (s sources) read() ([]byte, *desired, string, error) {
	var firstErr error
	candidates := []struct{ origin, path string }{
		{"computed", s.computed}, {"last-applied", s.lastApplied}, {"static", s.static},
	}
	for _, candidate := range candidates {
		if candidate.path == "" {
			continue
		}
		data, err := os.ReadFile(candidate.path)
		if err == nil {
			var d *desired
			if d, err = parse(data); err == nil {
				return data, d, candidate.origin, nil
			}
			// A document this program cannot read is passed over for the
			// next source, and said once: the node then runs on an older
			// document than the one it was given.
			if said := candidate.path + ": " + err.Error(); said != passedOver {
				passedOver = said
				log.Printf("the %s configuration is not usable: %v", candidate.origin, err)
			}
		}
		if firstErr == nil && !errors.Is(err, os.ErrNotExist) {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = errors.New("no configuration is available yet")
	}
	return nil, nil, "", firstErr
}
