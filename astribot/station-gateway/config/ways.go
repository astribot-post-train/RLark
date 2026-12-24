package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

func parseRoutes(declared []string) ([]*net.IPNet, error) {
	var parsed []*net.IPNet
	for _, text := range declared {
		_, network, err := net.ParseCIDR(text)
		if err != nil {
			return nil, fmt.Errorf("route: %w", err)
		}
		// The SiteNetwork's schema takes any prefix as the pool, which a relayed leaf routes whole.
		if network.String() == "0.0.0.0/0" {
			return nil, errors.New("default routes are forbidden")
		}
		parsed = append(parsed, network)
	}
	return parsed, nil
}

// Uplink is the way to one address outside the tunnel through a gateway of
// the node's own network.
type Uplink struct {
	Destination *net.IPNet // an IPv4 /32
	Gateway     net.IP
}

func parseUplinks(declared []tunneldoc.UplinkRoute) ([]Uplink, error) {
	var uplinks []Uplink
	for _, route := range declared {
		// The computation adds /32 to a dialled endpoint's address, which the schema lets be an IPv6 one.
		ip, dst, err := net.ParseCIDR(route.Destination)
		gateway := net.ParseIP(route.Gateway).To4()
		if err != nil || ip.To4() == nil || dst.String() != ip.String()+"/32" || gateway == nil {
			return nil, errors.New("uplink route requires an IPv4 /32 destination and gateway")
		}
		uplinks = append(uplinks, Uplink{dst, gateway})
	}
	return uplinks, nil
}

// Forward is a network beyond this node it carries the traffic of Sources to.
type Forward struct {
	Destination netip.Prefix
	Sources     []netip.Addr
}

func parseForwards(declared []tunneldoc.Forward) ([]Forward, error) {
	var forwards []Forward
	for _, d := range declared {
		destination, err := netip.ParsePrefix(d.Destination)
		if err != nil {
			return nil, fmt.Errorf("forward destination: %w", err)
		}
		f := Forward{Destination: destination}
		for _, text := range d.Sources {
			source, err := netip.ParseAddr(text)
			if err != nil {
				return nil, fmt.Errorf("forward source: %w", err)
			}
			f.Sources = append(f.Sources, source)
		}
		forwards = append(forwards, f)
	}
	return forwards, nil
}
