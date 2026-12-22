package main

import (
	"fmt"
	"log"
	"net"
	"slices"

	"github.com/vishvananda/netlink"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

// The protocol and metric of the routes this program installs, all in the
// main table.
const (
	routeProtocol = 242
	routePriority = 49321
	routeTable    = 254
)

// tunnelRoutes returns this program's routes on its own interface and those
// among them that wanted does not list. Protocol and metric are not proof of
// ownership on their own; together with the interface this program created and
// marked they are, and only then, and only when asked to prune, is a route
// stale and to be removed.
func tunnelRoutes(link netlink.Link, wanted []*net.IPNet, prune bool) (existing, stale []netlink.Route, err error) {
	existing, err = netlink.RouteListFiltered(netlink.FAMILY_ALL,
		&netlink.Route{LinkIndex: link.Attrs().Index, Protocol: routeProtocol}, netlink.RT_FILTER_OIF|netlink.RT_FILTER_PROTOCOL)
	if err != nil {
		return nil, nil, err
	}
	listed := make(map[string]bool, len(wanted))
	for _, dst := range wanted {
		listed[dst.String()] = true
	}
	for _, r := range existing {
		if r.Priority != routePriority || r.Dst == nil || listed[r.Dst.String()] {
			continue
		}
		if !prune {
			return nil, nil, fmt.Errorf("route %s requires manual removal before changing configuration", r.Dst)
		}
		stale = append(stale, r)
	}
	return existing, stale, nil
}

// replaceTunnelRoutes adds the wanted routes that are not among the existing,
// then removes the stale ones.
func replaceTunnelRoutes(link netlink.Link, wanted []*net.IPNet, existing, stale []netlink.Route) error {
	for _, dst := range wanted {
		if slices.ContainsFunc(existing, func(r netlink.Route) bool {
			return r.Dst != nil && r.Dst.String() == dst.String() && r.Priority == routePriority &&
				r.Gw == nil && r.Table == routeTable && r.Type == 1
		}) {
			continue
		}
		route := netlink.Route{LinkIndex: link.Attrs().Index, Dst: dst, Protocol: routeProtocol,
			Priority: routePriority, Table: routeTable, Type: 1}
		if err := netlink.RouteAdd(&route); err != nil {
			return fmt.Errorf("add route %s: %w", dst, err)
		}
	}
	for i := range stale {
		if err := netlink.RouteDel(&stale[i]); err != nil {
			return fmt.Errorf("remove route %s: %w", stale[i].Dst, err)
		}
	}
	return nil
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
func applyUplink(routes []tunneldoc.UplinkRoute, prune bool) error {
	wanted := map[string]bool{}
	for _, r := range routes {
		_, dst, _ := net.ParseCIDR(r.Destination)
		if err := setUplinkRoute(dst, net.ParseIP(r.Gateway).To4()); err != nil {
			return err
		}
		wanted[dst.String()] = true
	}
	if !prune {
		return nil
	}
	mine, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Protocol: routeProtocol, Table: routeTable},
		netlink.RT_FILTER_PROTOCOL|netlink.RT_FILTER_TABLE)
	if err != nil {
		return fmt.Errorf("inspect uplink routes: %w", err)
	}
	for i, r := range mine {
		uplink := r.Priority == routePriority && r.Gw != nil && r.Dst != nil
		if !uplink || wanted[r.Dst.String()] {
			continue
		}
		if err := netlink.RouteDel(&mine[i]); err != nil {
			return fmt.Errorf("remove uplink route %s: %w", r.Dst, err)
		}
		log.Printf("uplink route %s removed", r.Dst)
	}
	return nil
}

// setUplinkRoute puts the route to dst through gateway in place unless it is there already.
func setUplinkRoute(dst *net.IPNet, gateway net.IP) error {
	link, src, err := uplinkVia(gateway)
	if err != nil {
		return err
	}
	existing, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Dst: dst, Table: routeTable},
		netlink.RT_FILTER_DST|netlink.RT_FILTER_TABLE)
	if err != nil {
		return fmt.Errorf("inspect uplink route: %w", err)
	}
	route := netlink.Route{LinkIndex: link.Attrs().Index, Dst: dst, Gw: gateway, Src: src,
		Protocol: routeProtocol, Priority: routePriority, Table: routeTable}
	current := false
	for _, e := range existing {
		if e.Priority != routePriority {
			continue
		}
		if e.Protocol != routeProtocol {
			return fmt.Errorf("uplink route %s conflicts with a route of another origin at the same metric", dst)
		}
		if e.LinkIndex == route.LinkIndex && e.Gw.Equal(gateway) && e.Src.Equal(src) {
			current = true
		}
	}
	if current {
		return nil
	}
	if err := netlink.RouteReplace(&route); err != nil {
		return fmt.Errorf("set uplink route %s: %w", dst, err)
	}
	log.Printf("uplink route %s via %s from %s", dst, gateway, src)
	return nil
}
