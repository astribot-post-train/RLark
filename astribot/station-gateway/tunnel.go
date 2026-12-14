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
const routeProtocol = 242
const routePriority = 49321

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
		changed := !ok || want.Endpoint != nil && (got.Endpoint == nil || want.Endpoint.String() != got.Endpoint.String()) ||
			*want.PersistentKeepaliveInterval != got.PersistentKeepaliveInterval
		if changed || prefixesOf(want.AllowedIPs) != prefixesOf(got.AllowedIPs) {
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

var dialling redial

func (r *redial) due(d *desired, current *wgtypes.Device, now time.Time) bool {
	dialled := map[wgtypes.Key]bool{}
	for _, p := range d.peers {
		dialled[p.PublicKey] = p.Endpoint != nil
	}
	unanswered := false
	for _, p := range current.Peers {
		unanswered = unanswered || dialled[p.PublicKey] && now.Sub(p.LastHandshakeTime) > handshakeAge
	}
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

// uplinkVia finds the interface and the source address of a route through
// gateway: the interface that has an address in the gateway's network, and
// that address. A node dials from an address its own network gave it.
func uplinkVia(gateway net.IP) (netlink.Link, net.IP, error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, nil, fmt.Errorf("uplink interfaces: %w", err)
	}
	for _, link := range links {
		addrs, err := netlink.AddrList(link, netlink.FAMILY_V4)
		if err != nil {
			return nil, nil, fmt.Errorf("uplink addresses: %w", err)
		}
		for _, a := range addrs {
			if a.IPNet.Contains(gateway) {
				return link, a.IP.To4(), nil
			}
		}
	}
	return nil, nil, fmt.Errorf("no address of this node is in the network of the uplink gateway %s", gateway)
}

// applyUplink keeps this program's routes (its protocol and metric) through
// the uplink gateways as the document has them, replaced in one step and,
// with prune, removed. A route of another origin at another metric is left
// alone; while its metric is lower the kernel uses it.
func applyUplink(routes []uplinkRoute, prune bool) error {
	wanted := map[string]bool{}
	for _, r := range routes {
		_, dst, _ := net.ParseCIDR(r.Destination)
		gw := net.ParseIP(r.Gateway).To4()
		link, src, err := uplinkVia(gw)
		if err != nil {
			return err
		}
		wanted[dst.String()] = true
		existing, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Dst: dst, Table: 254},
			netlink.RT_FILTER_DST|netlink.RT_FILTER_TABLE)
		if err != nil {
			return fmt.Errorf("inspect uplink route: %w", err)
		}
		route := netlink.Route{LinkIndex: link.Attrs().Index, Dst: dst, Gw: gw, Src: src,
			Protocol: routeProtocol, Priority: routePriority, Table: 254}
		current := false
		for _, e := range existing {
			if e.Priority == routePriority && e.Protocol != routeProtocol {
				return fmt.Errorf("uplink route %s conflicts with a route of another origin at the same metric", dst)
			}
			current = current || e.Protocol == routeProtocol && e.Priority == routePriority &&
				e.LinkIndex == route.LinkIndex && e.Gw.Equal(gw) && e.Src.Equal(src)
		}
		if current {
			continue
		}
		if err := netlink.RouteReplace(&route); err != nil {
			return fmt.Errorf("set uplink route %s: %w", dst, err)
		}
		log.Printf("uplink route %s via %s from %s", dst, gw, src)
	}
	if !prune {
		return nil
	}
	mine, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Protocol: routeProtocol, Table: 254},
		netlink.RT_FILTER_PROTOCOL|netlink.RT_FILTER_TABLE)
	if err != nil {
		return fmt.Errorf("inspect uplink routes: %w", err)
	}
	for i := range mine {
		if r := mine[i]; r.Priority == routePriority && r.Gw != nil && r.Dst != nil && !wanted[r.Dst.String()] {
			if err := netlink.RouteDel(&mine[i]); err != nil {
				return fmt.Errorf("remove uplink route %s: %w", r.Dst, err)
			}
			log.Printf("uplink route %s removed", r.Dst)
		}
	}
	return nil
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
		if link, err = netlink.LinkByName(d.Interface); err != nil {
			return nil, err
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
	if link.Type() != "wireguard" || link.Attrs().Alias != owner {
		return nil, fmt.Errorf("interface %s is not owned by station gateway", d.Interface)
	}
	// Never add a new address alongside an existing one: address migration
	// requires a separate interface and an independently verified path.
	addresses, err := netlink.AddrList(link, netlink.FAMILY_V4)
	if err != nil {
		return nil, fmt.Errorf("inspect interface addresses: %w", err)
	}
	for _, address := range addresses {
		if address.IPNet == nil || address.IPNet.String() != d.address.IPNet.String() {
			return nil, fmt.Errorf("interface %s has a different IPv4 address; use a new interface for migration", d.Interface)
		}
	}
	return link, nil
}

// configureDevice sends the kernel device what differs from d. A node that
// dials and listens on no port of its own takes another port when redial is
// due, and nudges every peer that answers so that it learns the new port.
func configureDevice(d *desired, key wgtypes.Key) error {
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
	// A peer that answers learns the new port from the next packet it gets,
	// so each gets one now: what it sends meanwhile goes to the old.
	for _, p := range current.Peers {
		if time.Since(p.LastHandshakeTime) > handshakeAge || len(p.AllowedIPs) == 0 {
			continue
		}
		if conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: p.AllowedIPs[0].IP, Port: 9}); err == nil {
			conn.Write([]byte{0})
			conn.Close()
		}
	}
	return nil
}

// apply reconciles the kernel with d. With prune it removes the routes it
// installed on its own interface that d no longer lists; without it such a
// route stops reconciliation until an administrator removes it.
func apply(d *desired, key wgtypes.Key, prune bool) error {
	if d.PublicKey != "" && d.PublicKey != key.PublicKey().String() {
		return errors.New("configured interface public key does not match the host key")
	}
	link, err := ownInterface(d)
	if err != nil {
		return err
	}
	if err = applyUplink(d.UplinkRoutes, prune); err != nil {
		return err
	}
	// Preflight route removal before touching the device. Route protocol and
	// metric are not proof of ownership on their own; together with the
	// interface this program created and marked they are, and only then, and
	// only when asked to prune, is a route removed.
	existing, err := netlink.RouteListFiltered(netlink.FAMILY_ALL,
		&netlink.Route{LinkIndex: link.Attrs().Index, Protocol: routeProtocol}, netlink.RT_FILTER_OIF|netlink.RT_FILTER_PROTOCOL)
	if err != nil {
		return err
	}
	wanted := make(map[string]bool, len(d.routes))
	for _, dst := range d.routes {
		wanted[dst.String()] = true
	}
	var stale []netlink.Route
	for _, r := range existing {
		if r.Priority == routePriority && r.Dst != nil && !wanted[r.Dst.String()] {
			if !prune {
				return fmt.Errorf("route %s requires manual removal before changing configuration", r.Dst)
			}
			stale = append(stale, r)
		}
	}
	if err = configureDevice(d, key); err != nil {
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
	for _, dst := range d.routes {
		if slices.ContainsFunc(existing, func(r netlink.Route) bool {
			return r.Dst != nil && r.Dst.String() == dst.String() && r.Priority == routePriority &&
				r.Gw == nil && r.Table == 254 && r.Type == 1
		}) {
			continue
		}
		route := netlink.Route{LinkIndex: link.Attrs().Index, Dst: dst, Protocol: routeProtocol,
			Priority: routePriority, Table: 254, Type: 1}
		if err = netlink.RouteAdd(&route); err != nil {
			return fmt.Errorf("add route %s: %w", dst, err)
		}
	}
	for i := range stale {
		if err = netlink.RouteDel(&stale[i]); err != nil {
			return fmt.Errorf("remove route %s: %w", stale[i].Dst, err)
		}
	}
	return applyForwards(d.Forwards, d.Interface)
}
