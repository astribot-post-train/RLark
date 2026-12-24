package discovery

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/vishvananda/netlink"
)

// siteOf reads what the document declares. The SiteNetwork takes any text as a
// range; a bad one fails the scan and the relay here, not the document: the
// site's tunnels go through this hub.
func siteOf(declared *tunneldoc.Discovery) *site {
	s := &site{Discovery: declared}
	for _, text := range declared.Ranges {
		network, ok := tunneldoc.ParseRange(text)
		address := network.Addr()
		local := address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast()
		if !ok || !local {
			s.badRange = fmt.Errorf("discovery range %q is not a private IPv4 prefix of /22 or smaller", text)
			break
		}
		s.ranges = append(s.ranges, network)
	}
	return s
}

// networks are where the hub looks and what its relay reaches: the declared
// ranges and the networks it is attached to.
func (s *site) networks(attached []netip.Prefix) ([]netip.Prefix, error) {
	return slices.Concat(attached, s.ranges), s.badRange
}

// virtualLinks are the beginnings of the names of the interfaces whose
// networks are not the site's: its tunnel, and those of containers and of
// the cluster's own pod and service networks.
var virtualLinks = []string{"st-", "docker", "br-", "cali", "cni", "flannel", "vxlan", "tunl", "veth", "kube-ipvs"}

// attachedOf returns the private IPv4 networks of the interfaces, so a robot
// on any network the hub is on is found without declaring it. Public networks
// are strangers' and not looked at; one wider than /22 is looked at in the
// /22 around the hub's own address.
func attachedOf(interfaces map[string][]netip.Prefix) []netip.Prefix {
	var networks []netip.Prefix
	for name, assigned := range interfaces {
		if slices.ContainsFunc(virtualLinks, func(start string) bool { return strings.HasPrefix(name, start) }) {
			continue
		}
		for _, prefix := range assigned {
			if address := prefix.Addr(); address.Is4() && address.IsPrivate() {
				networks = append(networks, netip.PrefixFrom(address, max(prefix.Bits(), 22)).Masked())
			}
		}
	}
	slices.SortFunc(networks, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return slices.Compact(networks)
}

func attached() []netip.Prefix {
	links, _ := net.Interfaces()
	interfaces := map[string][]netip.Prefix{}
	for _, link := range links {
		if link.Flags&net.FlagUp == 0 {
			continue
		}
		assigned, _ := link.Addrs()
		interfaces[link.Name] = ipv4Prefixes(assigned)
	}
	return attachedOf(interfaces)
}

// ownAddresses are the IPv4 addresses of the host's own interfaces, which are
// never another machine on the site's network.
func ownAddresses() []netip.Addr {
	var own []netip.Addr
	assigned, _ := net.InterfaceAddrs()
	for _, prefix := range ipv4Prefixes(assigned) {
		own = append(own, prefix.Addr())
	}
	return own
}

// ipv4Prefixes are the IPv4 addresses among those assigned to interfaces, each
// with the length of its network.
func ipv4Prefixes(assigned []net.Addr) []netip.Prefix {
	var prefixes []netip.Prefix
	for _, entry := range assigned {
		if network, ok := entry.(*net.IPNet); ok && network.IP.To4() != nil {
			address, _ := netip.AddrFromSlice(network.IP.To4())
			bits, _ := network.Mask.Size()
			prefixes = append(prefixes, netip.PrefixFrom(address, bits))
		}
	}
	return prefixes
}

// addresses are the host addresses of the networks, each once.
func addresses(networks []netip.Prefix) []netip.Addr {
	var all []netip.Addr
	for _, prefix := range networks {
		var hosts []netip.Addr
		for address := prefix.Addr(); prefix.Contains(address); address = address.Next() {
			hosts = append(hosts, address)
		}
		if prefix.Bits() < 31 { // the network's own and its broadcast address
			hosts = hosts[1 : len(hosts)-1]
		}
		all = append(all, hosts...)
	}
	slices.SortFunc(all, netip.Addr.Compare)
	return slices.Compact(all)
}

// neighbour is the hardware address the kernel has learned for an address.
func neighbour(address string) string {
	neighbours, err := netlink.NeighList(0, netlink.FAMILY_V4)
	if err != nil {
		return ""
	}
	for _, entry := range neighbours {
		if entry.IP.String() == address && len(entry.HardwareAddr) == 6 {
			return entry.HardwareAddr.String()
		}
	}
	return ""
}
