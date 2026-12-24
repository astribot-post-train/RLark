// Package config reads the document of a node's tunnel into what the kernel takes.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/forward"
	"github.com/rlinf/rlark/astribot/station-gateway/routes"
	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// document is the file as a machine may hold it. Parse refuses unknown
// fields: the ownership fields, which station-controller does not write, are
// those of documents laid down by hand. Nothing reads a node UID.
type document struct {
	tunneldoc.NodeConfig
	Peers     []peer `json:"peers"` // in place of NodeConfig's
	NodeUID   string `json:"nodeUID,omitempty"`
	PublicKey string `json:"publicKey,omitempty"`
}
type peer struct {
	tunneldoc.Peer
	NodeUID string `json:"nodeUID,omitempty"`
}

// Desired is the document in the types it is applied in.
type Desired struct {
	Interface  string
	PublicKey  string // the interface's, "" when the document does not say
	ListenPort int
	MTU        int
	Address    *netlink.Addr
	Peers      []wgtypes.PeerConfig
	Routes     []*net.IPNet
	Uplinks    []routes.Uplink
	Forwards   []forward.Forward
	Names      []tunneldoc.HostName
	DNS        []string
	Discovery  *tunneldoc.Discovery
}

// Dialled are the peers this node dials: those the document gives an endpoint.
func (d *Desired) Dialled() []wgtypes.PeerConfig {
	var peers []wgtypes.PeerConfig
	for _, p := range d.Peers {
		if p.Endpoint != nil {
			peers = append(peers, p)
		}
	}
	return peers
}

func (d *Desired) Dials(key wgtypes.Key) bool {
	return slices.ContainsFunc(d.Dialled(), func(p wgtypes.PeerConfig) bool { return p.PublicKey == key })
}

func Parse(data []byte) (*Desired, error) {
	var c document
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
	d := &Desired{Interface: c.Interface, PublicKey: c.PublicKey, ListenPort: c.ListenPort, MTU: c.MTU,
		Names: c.Names, DNS: c.DNS, Discovery: c.Discovery}
	var err error
	if d.Address, err = netlink.ParseAddr(c.Address); err != nil {
		return nil, fmt.Errorf("address: %w", err)
	}
	if d.Peers, err = peerConfigs(c.Peers); err != nil {
		return nil, err
	}
	if d.Routes, err = parseRoutes(c.Routes); err != nil {
		return nil, err
	}
	if d.Uplinks, err = routes.ParseUplinks(c.UplinkRoutes); err != nil {
		return nil, err
	}
	if d.Forwards, err = forward.Parse(c.Forwards); err != nil {
		return nil, err
	}
	return d, nil
}

func parseRoutes(declared []string) ([]*net.IPNet, error) {
	var parsed []*net.IPNet
	for _, text := range declared {
		_, network, err := net.ParseCIDR(text)
		if err != nil {
			return nil, fmt.Errorf("route: %w", err)
		}
		if network.String() == "0.0.0.0/0" || network.String() == "::/0" {
			return nil, errors.New("default routes are forbidden")
		}
		parsed = append(parsed, network)
	}
	return parsed, nil
}

// validate checks the fields of the document that Parse does not turn into
// kernel values.
func (c *document) validate() error {
	const longestName = unix.IFNAMSIZ - 1
	if c.Interface == "" || len(c.Interface) > longestName || strings.ContainsAny(c.Interface, "/ \t\n") {
		return errors.New("invalid interface name")
	}
	validPort := c.ListenPort >= 0 && c.ListenPort <= 65535
	validMTU := c.MTU >= 576 && c.MTU <= 9000
	if !validPort || !validMTU {
		return errors.New("invalid listen port or MTU")
	}
	// Station API puts the site's Secret into the document whatever it holds.
	if c.Discovery != nil && c.Discovery.RelayToken != "" && !tunneldoc.ValidRelayToken(c.Discovery.RelayToken) {
		return errors.New("invalid discovery relay token")
	}
	if c.PublicKey != "" {
		// Base64 decoding passes over line ends, which wireguard.Apply's comparison does not.
		if _, err := wgtypes.ParseKey(c.PublicKey); err != nil || strings.ContainsAny(c.PublicKey, "\r\n") {
			return errors.New("invalid interface public key")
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
	return nil
}

// peerConfigs turns the document's peers into the kernel's, refusing a key or
// an allowed prefix that two peers share.
func peerConfigs(peers []peer) ([]wgtypes.PeerConfig, error) {
	var configs []wgtypes.PeerConfig
	keys := map[wgtypes.Key]bool{}
	prefixes := map[string]bool{}
	for _, p := range peers {
		config, err := p.config()
		if err != nil {
			return nil, err
		}
		if keys[config.PublicKey] {
			return nil, errors.New("duplicate peer key")
		}
		keys[config.PublicKey] = true
		for _, allowed := range config.AllowedIPs {
			if prefixes[allowed.String()] {
				return nil, fmt.Errorf("duplicate allowed prefix %s", &allowed)
			}
			prefixes[allowed.String()] = true
		}
		configs = append(configs, config)
	}
	return configs, nil
}

// config is the peer as the kernel takes it.
func (p peer) config() (wgtypes.PeerConfig, error) {
	key, err := wgtypes.ParseKey(p.PublicKey)
	if err != nil {
		return wgtypes.PeerConfig{}, fmt.Errorf("peer public key: %w", err)
	}
	if p.KeepaliveSeconds < 0 || p.KeepaliveSeconds > 3600 {
		return wgtypes.PeerConfig{}, errors.New("invalid keepalive")
	}
	keepalive := time.Duration(p.KeepaliveSeconds) * time.Second
	config := wgtypes.PeerConfig{PublicKey: key, ReplaceAllowedIPs: true, PersistentKeepaliveInterval: &keepalive}
	if p.Endpoint != "" {
		if config.Endpoint, err = net.ResolveUDPAddr("udp", p.Endpoint); err != nil {
			return wgtypes.PeerConfig{}, fmt.Errorf("endpoint: %w", err)
		}
	}
	for _, text := range p.AllowedIPs {
		_, allowed, err := net.ParseCIDR(text)
		if err != nil {
			return wgtypes.PeerConfig{}, fmt.Errorf("allowed IP: %w", err)
		}
		config.AllowedIPs = append(config.AllowedIPs, *allowed)
	}
	if len(config.AllowedIPs) == 0 {
		return wgtypes.PeerConfig{}, errors.New("peer requires allowed IPs")
	}
	return config, nil
}

// Sources are the places a node's configuration can come from, in order of
// preference. A pod's gateway has no static file.
type Sources struct {
	// Computed is written by the station-agent container from Station API's
	// answer to this node's enrollment.
	Computed string
	// LastApplied is this node's copy of the last computed document it
	// reconciled, kept beside the private key so that a restart with Station
	// API unreachable brings the same tunnel back.
	LastApplied string
	// Static is the installer's file on a machine whose service this is. It
	// bootstraps a node that cannot reach Station API without the tunnel.
	Static string
	// passedOver is what Read last said of an unusable document.
	passedOver statelog.Last
}

// Read returns the first document that exists and parses, and its origin.
func (s *Sources) Read() ([]byte, *Desired, string, error) {
	var firstErr error
	candidates := []struct{ origin, path string }{
		{"computed", s.Computed}, {"last-applied", s.LastApplied}, {"static", s.Static},
	}
	for _, candidate := range candidates {
		if candidate.path == "" {
			continue
		}
		data, err := os.ReadFile(candidate.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil {
			var d *Desired
			if d, err = Parse(data); err == nil {
				return data, d, candidate.origin, nil
			}
			// A document this program cannot read is passed over for the
			// next source, and said once: the node then runs on an older
			// document than the one it was given.
			s.passedOver.Say("", fmt.Sprintf("the %s configuration is not usable: %v", candidate.origin, err))
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = errors.New("no configuration is available yet")
	}
	return nil, nil, "", firstErr
}
