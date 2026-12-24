package main

import (
	"errors"
	"fmt"
	"log"
	"net"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

// The protocol and metric of the routes this program installs, all in the
// main table.
const (
	routeProtocol = 242
	routePriority = 49321
	routeTable    = 254
)

// wayTo asks the kernel for the node's route to address and the interface it
// leaves through.
func wayTo(address net.IP) (netlink.Route, netlink.Link, error) {
	routes, err := netlink.RouteGet(address)
	if err != nil {
		return netlink.Route{}, nil, fmt.Errorf("no route to %s: %w", address, err)
	}
	link, err := netlink.LinkByIndex(routes[0].LinkIndex)
	if err != nil {
		return netlink.Route{}, nil, fmt.Errorf("interface of the route to %s: %w", address, err)
	}
	return routes[0], link, nil
}

// tunnelRoutes returns this program's routes on its own interface and those
// among them that wanted does not list. Protocol and metric are not proof of
// ownership on their own; together with the interface this program created and
// marked they are, and only then is a route stale and to be removed.
func tunnelRoutes(link netlink.Link, wanted []*net.IPNet) (existing, stale []netlink.Route, err error) {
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
		if r.Priority == routePriority && !listed[r.Dst.String()] {
			stale = append(stale, r)
		}
	}
	return existing, stale, nil
}

// replaceTunnelRoutes adds the wanted routes that are not among the existing,
// then removes the stale ones.
func replaceTunnelRoutes(link netlink.Link, wanted []*net.IPNet, existing, stale []netlink.Route) error {
	installed := map[string]bool{}
	for _, r := range existing {
		if r.Priority == routePriority && r.Gw == nil && r.Table == routeTable && r.Type == unix.RTN_UNICAST {
			installed[r.Dst.String()] = true
		}
	}
	for _, dst := range wanted {
		if installed[dst.String()] {
			continue
		}
		route := netlink.Route{LinkIndex: link.Attrs().Index, Dst: dst, Protocol: routeProtocol,
			Priority: routePriority, Table: routeTable, Type: unix.RTN_UNICAST}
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

// uplinkRoute is the way to one address outside the tunnel through a gateway of
// the node's own network.
type uplinkRoute struct {
	dst     *net.IPNet // an IPv4 /32
	gateway net.IP
}

func parseUplinks(routes []tunneldoc.UplinkRoute) ([]uplinkRoute, error) {
	var uplinks []uplinkRoute
	for _, route := range routes {
		ip, dst, err := net.ParseCIDR(route.Destination)
		gateway := net.ParseIP(route.Gateway).To4()
		if err != nil || ip.To4() == nil || dst.String() != ip.String()+"/32" || gateway == nil {
			return nil, errors.New("uplink route requires an IPv4 /32 destination and gateway")
		}
		uplinks = append(uplinks, uplinkRoute{dst, gateway})
	}
	return uplinks, nil
}

// applyUplink keeps this program's routes (its protocol and metric) through
// the uplink gateways as the document has them, replaced in one step and
// removed when it drops them. A route of another origin at another metric is left
// alone; while its metric is lower the kernel uses it.
func applyUplink(uplinks []uplinkRoute) error {
	wanted := map[string]bool{}
	for _, uplink := range uplinks {
		if err := uplink.set(); err != nil {
			return err
		}
		wanted[uplink.dst.String()] = true
	}
	mine, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Protocol: routeProtocol, Table: routeTable},
		netlink.RT_FILTER_PROTOCOL|netlink.RT_FILTER_TABLE)
	if err != nil {
		return fmt.Errorf("inspect uplink routes: %w", err)
	}
	for i, r := range mine {
		viaGateway := r.Priority == routePriority && r.Gw != nil
		if !viaGateway || wanted[r.Dst.String()] {
			continue
		}
		if err := netlink.RouteDel(&mine[i]); err != nil {
			return fmt.Errorf("remove uplink route %s: %w", r.Dst, err)
		}
		log.Printf("uplink route %s removed", r.Dst)
	}
	return nil
}

// set puts the route in place unless it is there already.
func (u uplinkRoute) set() error {
	link, src, err := uplinkVia(u.gateway)
	if err != nil {
		return err
	}
	route := netlink.Route{LinkIndex: link.Attrs().Index, Dst: u.dst, Gw: u.gateway, Src: src,
		Protocol: routeProtocol, Priority: routePriority, Table: routeTable}
	installed, err := uplinkInstalled(route)
	if err != nil || installed {
		return err
	}
	if err := netlink.RouteReplace(&route); err != nil {
		return fmt.Errorf("set uplink route %s: %w", u.dst, err)
	}
	log.Printf("uplink route %s via %s from %s", u.dst, u.gateway, src)
	return nil
}

// uplinkInstalled is whether the kernel has the route. It refuses a route of
// another origin that the kernel could not tell from this one by its metric.
func uplinkInstalled(route netlink.Route) (bool, error) {
	existing, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Dst: route.Dst, Table: routeTable},
		netlink.RT_FILTER_DST|netlink.RT_FILTER_TABLE)
	if err != nil {
		return false, fmt.Errorf("inspect uplink route: %w", err)
	}
	installed := false
	for _, e := range existing {
		if e.Priority != routePriority {
			continue
		}
		if e.Protocol != routeProtocol {
			return false, fmt.Errorf("uplink route %s conflicts with a route of another origin at the same metric", route.Dst)
		}
		if e.LinkIndex == route.LinkIndex && e.Gw.Equal(route.Gw) && e.Src.Equal(route.Src) {
			installed = true
		}
	}
	return installed, nil
}
