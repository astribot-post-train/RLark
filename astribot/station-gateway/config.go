package main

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

	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// config is the document as a machine may hold it. parse refuses unknown
// fields: the ownership fields, which station-controller does not write, are
// those of documents laid down by hand. Nothing reads a node UID.
type config struct {
	tunneldoc.NodeConfig
	Peers     []peer `json:"peers"` // in place of NodeConfig's
	NodeUID   string `json:"nodeUID,omitempty"`
	PublicKey string `json:"publicKey,omitempty"`
}
type peer struct {
	tunneldoc.Peer
	NodeUID string `json:"nodeUID,omitempty"`
}
type desired struct {
	config
	address *netlink.Addr
	peers   []wgtypes.PeerConfig
	routes  []*net.IPNet
	// uplinks and forwards are the document's, in the types they are applied in.
	uplinks  []uplinkRoute
	forwards []forward
}

// dialled are the peers this node dials: those the document gives an endpoint.
func (d *desired) dialled() []wgtypes.PeerConfig {
	var peers []wgtypes.PeerConfig
	for _, p := range d.peers {
		if p.Endpoint != nil {
			peers = append(peers, p)
		}
	}
	return peers
}

func (d *desired) dials(key wgtypes.Key) bool {
	return slices.ContainsFunc(d.dialled(), func(p wgtypes.PeerConfig) bool { return p.PublicKey == key })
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
	if d.uplinks, err = parseUplinks(c.UplinkRoutes); err != nil {
		return nil, err
	}
	if d.forwards, err = parseForwards(c.Forwards); err != nil {
		return nil, err
	}
	return d, nil
}

// validate checks the fields of the document that parse does not turn into
// kernel values.
func (c *config) validate() error {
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
		// Base64 decoding passes over line ends, which apply's comparison does not.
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
	// passedOver is what read last said of an unusable document.
	passedOver statelog.Last
}

// read returns the first document that exists and parses, and its origin.
func (s *sources) read() ([]byte, *desired, string, error) {
	var firstErr error
	candidates := []struct{ origin, path string }{
		{"computed", s.computed}, {"last-applied", s.lastApplied}, {"static", s.static},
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
			var d *desired
			if d, err = parse(data); err == nil {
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
