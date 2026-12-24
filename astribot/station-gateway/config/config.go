// Package config reads the document of a node's tunnel into what the kernel takes.
package config

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/statelog"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// Desired is the document in the types it is applied in.
type Desired struct {
	Interface  string
	ListenPort int
	MTU        int
	Address    *netlink.Addr
	Peers      []wgtypes.PeerConfig
	Routes     []*net.IPNet
	Uplinks    []Uplink
	Forwards   []Forward
	Names      []tunneldoc.HostName
	DNS        []string
	Discovery  *tunneldoc.Discovery
}

// Dialled are the peers this node dials: those the document gives an endpoint.
func (d *Desired) Dialled() []wgtypes.PeerConfig {
	return slices.DeleteFunc(slices.Clone(d.Peers), func(p wgtypes.PeerConfig) bool { return p.Endpoint == nil })
}

func (d *Desired) Dials(key wgtypes.Key) bool {
	return slices.ContainsFunc(d.Dialled(), func(p wgtypes.PeerConfig) bool { return p.PublicKey == key })
}

// Parse reads a document station-controller computed: what the SiteNetwork's
// schema or the computation bounds is not checked again. A field it does not
// know is refused, since a newer document's meaning would be lost.
func Parse(data []byte) (*Desired, error) {
	var c tunneldoc.NodeConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	// The schema bounds the name's length alone. A document refused here leaves
	// the node on the one before, and its tunnel up.
	if c.Interface == "" || strings.ContainsAny(c.Interface, "/ \t\n") {
		return nil, errors.New("invalid interface name")
	}
	// Station API puts the site's Secret into the document whatever it holds.
	if c.Discovery != nil && c.Discovery.RelayToken != "" && !tunneldoc.ValidRelayToken(c.Discovery.RelayToken) {
		return nil, errors.New("invalid discovery relay token")
	}
	d := &Desired{Interface: c.Interface, ListenPort: c.ListenPort, MTU: c.MTU,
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
	if d.Uplinks, err = parseUplinks(c.UplinkRoutes); err != nil {
		return nil, err
	}
	if d.Forwards, err = parseForwards(c.Forwards); err != nil {
		return nil, err
	}
	return d, nil
}

func peerConfigs(peers []tunneldoc.Peer) ([]wgtypes.PeerConfig, error) {
	var configs []wgtypes.PeerConfig
	for _, p := range peers {
		config, err := peerConfig(p)
		if err != nil {
			return nil, err
		}
		configs = append(configs, config)
	}
	return configs, nil
}

func peerConfig(p tunneldoc.Peer) (wgtypes.PeerConfig, error) {
	key, err := wgtypes.ParseKey(p.PublicKey)
	if err != nil {
		return wgtypes.PeerConfig{}, fmt.Errorf("peer public key: %w", err)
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
	// The computation takes from a peer what would route a dialled endpoint into the tunnel, and may leave it nothing.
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

// Configuration is a source's document as Read found it.
type Configuration struct {
	Data    []byte
	Desired *Desired
	Origin  string
}

// Read returns the first document that exists and parses. A source without a
// path does not exist.
func (s *Sources) Read() (Configuration, error) {
	var firstErr error
	candidates := []struct{ origin, path string }{
		{"computed", s.Computed}, {"last-applied", s.LastApplied}, {"static", s.Static},
	}
	for _, candidate := range candidates {
		data, err := os.ReadFile(candidate.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			firstErr = cmp.Or(firstErr, err)
			continue
		}
		d, err := Parse(data)
		if err == nil {
			return Configuration{data, d, candidate.origin}, nil
		}
		// A document this program cannot read is passed over for the
		// next source, and said once: the node then runs on an older
		// document than the one it was given.
		s.passedOver.Say("", fmt.Sprintf("the %s configuration is not usable: %v", candidate.origin, err))
		firstErr = cmp.Or(firstErr, err)
	}
	return Configuration{}, cmp.Or(firstErr, errors.New("no configuration is available yet"))
}
