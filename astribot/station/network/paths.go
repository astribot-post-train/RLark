package network

import (
	"net/netip"
	"slices"
)

// uplinkRoutes: behind its uplink a node reaches only what is routed through
// it, the endpoints it dials and its site's name servers.
func uplinkRoutes(self *node, dialed []netip.Addr) []UplinkRoute {
	uplink := self.Uplink
	if uplink == nil && self.Role == RoleLeaf {
		uplink = self.site.LeafUplink
	}
	if uplink == nil {
		return nil
	}
	destinations := make([]string, 0, len(dialed)+len(self.site.DNS))
	for _, endpoint := range dialed {
		destinations = append(destinations, endpoint.String())
	}
	destinations = append(destinations, self.site.DNS...)
	var routes []UplinkRoute
	seen := map[string]bool{}
	for _, destination := range destinations {
		if !seen[destination] {
			seen[destination] = true
			routes = append(routes, UplinkRoute{Destination: destination + "/32", Gateway: uplink.Gateway})
		}
	}
	return routes
}

// carried is what self routes to other: other's tunnel address, what lies
// beyond other for self's site, all of the pool where other is self's relay,
// and the relayed leaves self cannot dial where other relays.
func carried(self, other *node, nodes []*node, pool netip.Prefix) []netip.Prefix {
	prefixes := []netip.Prefix{netip.PrefixFrom(other.address, 32)}
	if other.Site != self.Site {
		prefixes = append(prefixes, beyond(other, self.Site)...)
	}
	if self.relay == other {
		prefixes = append(prefixes, pool)
		// What lies behind the relay's other tunnels and is not a
		// tunnel address: the leaf has no tunnel of its own to it.
		for _, far := range nodes {
			if far != self && far != other && far.Site != self.Site && !dialable(self, far) && dialable(other, far) {
				prefixes = append(prefixes, beyond(far, self.Site)...)
			}
		}
	}
	if other.Relay && self.Role == RoleHub {
		// A hub that a relayed leaf cannot dial still has to answer it.
		for _, leaf := range nodes {
			if leaf.relay == other && !dialable(self, leaf) {
				prefixes = append(prefixes, netip.PrefixFrom(leaf.address, 32))
			}
		}
	}
	return prefixes
}

// dial returns the endpoint from uses to open the tunnel to to.
func dial(from, to *node) (netip.AddrPort, bool) {
	local := from.Site == to.Site || slices.Contains(from.site.Reaches, to.Site)
	// A leaf of a site whose leaves stay local reaches the outside through its hub.
	usesPublic := from.Role != RoleLeaf || !from.site.LeavesLocalOnly
	var public netip.AddrPort
	for _, endpoint := range to.endpoints {
		if endpoint.scope == ScopeSite && local {
			return endpoint.address, true
		}
		if endpoint.scope == ScopePublic && usesPublic && !public.IsValid() {
			public = endpoint.address
		}
	}
	return public, public.IsValid()
}

// beyond lists what a member of site reaches through far besides far's tunnel
// address: its node address and the prefixes it advertises to that site.
func beyond(far *node, site string) []netip.Prefix {
	var prefixes []netip.Prefix
	if far.routable != far.address {
		prefixes = append(prefixes, netip.PrefixFrom(far.routable, 32))
	}
	for _, advertisement := range far.advertised {
		if advertisement.isFor(site) {
			prefixes = append(prefixes, advertisement.prefix)
		}
	}
	return prefixes
}

// forwards lists, for every prefix self advertises with Forward, the tunnel
// addresses of the members of the sites it is advertised to: those its
// station-gateway lets through to the prefix.
func forwards(self *node, nodes []*node) []Forward {
	var destinations []netip.Prefix
	for _, advertisement := range self.advertised {
		if advertisement.forward && !slices.Contains(destinations, advertisement.prefix) {
			destinations = append(destinations, advertisement.prefix)
		}
	}
	var out []Forward
	for _, destination := range destinations {
		// A prefix may be advertised more than once, each time to other sites.
		receives := func(site string) bool {
			return slices.ContainsFunc(self.advertised, func(a advertisement) bool {
				return a.forward && a.prefix == destination && a.isFor(site)
			})
		}
		var sources []string
		for _, receiver := range nodes {
			if receiver.Site != self.Site && receives(receiver.Site) {
				sources = append(sources, receiver.address.String())
			}
		}
		if len(sources) > 0 {
			out = append(out, Forward{Destination: destination.String(), Sources: sources})
		}
	}
	return out
}

// dialable reports whether two members share a tunnel: one side can dial
// the other, and hubs of one site link only when it meshes.
func dialable(a, b *node) bool {
	if a.Site == b.Site && a.Role == RoleHub && b.Role == RoleHub && !a.site.Mesh {
		return false
	}
	_, forward := dial(a, b)
	_, backward := dial(b, a)
	return forward || backward
}

// reaches follows the computed configurations from one member to another's
// address: directly, through one relay, or on the site's own network.
func reaches(configs map[string]NodeConfig, nodes []*node, from, to *node) bool {
	if from.Site == to.Site && to.routable != to.address && from.routable != from.address {
		return true
	}
	next := nextHop(configs[from.ID], to.routable)
	if next == "" {
		return false
	}
	if next == to.PublicKey {
		return true
	}
	for _, relay := range nodes {
		if relay.PublicKey == next {
			return nextHop(configs[relay.ID], to.routable) == to.PublicKey
		}
	}
	return false
}

// nextHop is WireGuard's cryptokey routing: the peer with the longest prefix.
func nextHop(config NodeConfig, target netip.Addr) string {
	best, key := -1, ""
	for _, peer := range config.Peers {
		for _, allowed := range peer.AllowedIPs {
			prefix := netip.MustParsePrefix(allowed)
			if prefix.Contains(target) && prefix.Bits() > best {
				best, key = prefix.Bits(), peer.PublicKey
			}
		}
	}
	return key
}
