package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const owner = "rlark-station-gateway/v1"

// owned is whether the interface is the WireGuard device this program made and marked.
func owned(link netlink.Link) bool {
	return link.Type() == "wireguard" && link.Attrs().Alias == owner
}

// deviceConfig returns only what differs from the kernel device. An unchanged
// peer is not sent at all, so adding or removing one node never touches the
// sessions of the others; a peer without a configured endpoint keeps the one
// the kernel learned.
func deviceConfig(d *desired, key wgtypes.Key, current *wgtypes.Device) (wgtypes.Config, bool) {
	var cfg wgtypes.Config
	if current.PrivateKey != key {
		cfg.PrivateKey = &key
	}
	if d.ListenPort != 0 && current.ListenPort != d.ListenPort {
		port := d.ListenPort
		cfg.ListenPort = &port
	}
	prefixesOf := func(ips []net.IPNet) string {
		texts := make([]string, 0, len(ips))
		for _, ip := range ips {
			texts = append(texts, ip.String())
		}
		sort.Strings(texts)
		return strings.Join(texts, ",")
	}
	existing := make(map[wgtypes.Key]wgtypes.Peer, len(current.Peers))
	for _, p := range current.Peers {
		existing[p.PublicKey] = p
	}
	wanted := make(map[wgtypes.Key]bool, len(d.peers))
	for _, want := range d.peers {
		wanted[want.PublicKey] = true
		got, ok := existing[want.PublicKey]
		endpointMoved := want.Endpoint != nil && (got.Endpoint == nil || want.Endpoint.String() != got.Endpoint.String())
		keepaliveChanged := *want.PersistentKeepaliveInterval != got.PersistentKeepaliveInterval
		prefixesChanged := prefixesOf(want.AllowedIPs) != prefixesOf(got.AllowedIPs)
		if !ok || endpointMoved || keepaliveChanged || prefixesChanged {
			cfg.Peers = append(cfg.Peers, want)
		}
	}
	for _, got := range current.Peers {
		if !wanted[got.PublicKey] {
			cfg.Peers = append(cfg.Peers, wgtypes.PeerConfig{PublicKey: got.PublicKey, Remove: true})
		}
	}
	return cfg, cfg.PrivateKey != nil || cfg.ListenPort != nil || len(cfg.Peers) > 0
}

// redial is what a node without a listen port of its own remembers between
// passes. A NAT entry that outlived a restart can stop carrying answers while
// both ends keep it alive, so the node takes another port when a dialled peer
// does not answer: after half a minute, then twice as long each time.
type redial struct {
	since time.Time
	wait  time.Duration
}

const redialFirst, redialLongest, handshakeAge = 30 * time.Second, 16 * time.Minute, 3 * time.Minute

func (r *redial) due(d *desired, current *wgtypes.Device, now time.Time) bool {
	unanswered := slices.ContainsFunc(current.Peers, func(p wgtypes.Peer) bool {
		return d.dials(p.PublicKey) && now.Sub(p.LastHandshakeTime) > handshakeAge
	})
	if !unanswered || r.since.IsZero() {
		r.since, r.wait = now, redialFirst
		return false
	}
	if now.Sub(r.since) < r.wait {
		return false
	}
	r.since, r.wait = now, min(2*r.wait, redialLongest)
	return true
}

// ownInterface returns the WireGuard interface of d, created and marked as
// this program's when it is not there, and refuses one this program did not
// make or that has another address.
func ownInterface(d *desired) (netlink.Link, error) {
	link, err := netlink.LinkByName(d.Interface)
	var notFound netlink.LinkNotFoundError
	if errors.As(err, &notFound) {
		link = &netlink.GenericLink{LinkAttrs: netlink.LinkAttrs{Name: d.Interface, Alias: owner}, LinkType: "wireguard"}
		if err = netlink.LinkAdd(link); err != nil {
			return nil, fmt.Errorf("create interface: %w", err)
		}
		// Some kernels ignore IFLA_IFALIAS in RTM_NEWLINK, so the alias is
		// set again, only after this program's own exclusive creation.
		if err = netlink.LinkSetAlias(link, owner); err != nil {
			return nil, fmt.Errorf("mark new interface: %w", err)
		}
		// Read back: the check below then sees whether the kernel kept it.
		if link, err = netlink.LinkByName(d.Interface); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if !owned(link) {
		return nil, fmt.Errorf("interface %s is not owned by station gateway", d.Interface)
	}
	// Never add a new address alongside an existing one: address migration
	// requires a separate interface and an independently verified path.
	addresses, err := netlink.AddrList(link, netlink.FAMILY_V4)
	if err != nil {
		return nil, fmt.Errorf("inspect interface addresses: %w", err)
	}
	for _, address := range addresses {
		if address.IPNet.String() != d.address.IPNet.String() {
			return nil, fmt.Errorf("interface %s has a different IPv4 address; use a new interface for migration", d.Interface)
		}
	}
	return link, nil
}

// configureDevice sends the kernel device what differs from d. A node that
// dials and listens on no port of its own takes another port when redial is
// due, and nudges every peer that answers so that it learns the new port.
func configureDevice(d *desired, key wgtypes.Key, dialling *redial) error {
	c, err := wgctrl.New()
	if err != nil {
		return err
	}
	defer c.Close()
	current, err := c.Device(d.Interface)
	if err != nil {
		return fmt.Errorf("observe wireguard: %w", err)
	}
	config, changed := deviceConfig(d, key, current)
	if d.ListenPort == 0 && dialling.due(d, current, time.Now()) {
		log.Printf("a dialled peer has not answered from port %d: taking another port", current.ListenPort)
		config.ListenPort, changed = new(int), true
	}
	if !changed {
		return nil
	}
	if err = c.ConfigureDevice(d.Interface, config); err != nil {
		return fmt.Errorf("configure wireguard: %w", err)
	}
	if config.ListenPort == nil || *config.ListenPort != 0 {
		return nil
	}
	nudge(d, current)
	return nil
}

// nudge sends every peer that answers a packet through the tunnel. A peer
// learns the node's new port from the next packet it gets; what it sends
// meanwhile goes to the old.
func nudge(d *desired, current *wgtypes.Device) {
	answered := map[wgtypes.Key]bool{}
	for _, p := range current.Peers {
		answered[p.PublicKey] = time.Since(p.LastHandshakeTime) <= handshakeAge
	}
	for _, p := range d.peers {
		if !answered[p.PublicKey] {
			continue
		}
		if conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: p.AllowedIPs[0].IP, Port: 9}); err == nil {
			conn.Write([]byte{0})
			conn.Close()
		}
	}
}

// apply reconciles the kernel with d, and removes the routes it installed on
// its own interface that d no longer lists.
func apply(d *desired, key wgtypes.Key, dialling *redial) error {
	if d.PublicKey != "" && d.PublicKey != key.PublicKey().String() {
		return errors.New("configured interface public key does not match the host key")
	}
	link, err := ownInterface(d)
	if err != nil {
		return err
	}
	if err = applyUplink(d.uplinks); err != nil {
		return err
	}
	// The routes are read before the device is touched.
	existing, stale, err := tunnelRoutes(link, d.routes)
	if err != nil {
		return err
	}
	if err = configureDevice(d, key, dialling); err != nil {
		return err
	}
	if err = netlink.LinkSetMTU(link, d.MTU); err != nil {
		return err
	}
	if err = netlink.AddrReplace(link, d.address); err != nil {
		return err
	}
	if err = netlink.LinkSetUp(link); err != nil {
		return err
	}
	return replaceTunnelRoutes(link, d.routes, existing, stale)
}
