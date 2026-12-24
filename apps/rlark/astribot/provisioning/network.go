// Package provisioning implements Astribot member setup policies.
package provisioning

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	stationnetwork "github.com/rlinf/rlark/astribot/station/network"
)

// OriginName is the global name of the registry every site's registry is a copy of: a new site pulls from it
// through the tunnel until it has a cache of its own (site-registry, role=cache).
const OriginName = "origin.rlark.internal"

// ClusterTypeLabel records the site classification of a Cluster.
const ClusterTypeLabel = "rlark.io/cluster-type"

func ValidClusterType(value string) bool { return value == "gpu" || value == "robot" }

// NameAddress is the address names give name, if any.
func NameAddress(names []stationv1alpha1.SiteNetworkName, name string) string {
	if i := slices.IndexFunc(names, func(n stationv1alpha1.SiteNetworkName) bool { return n.Name == name }); i >= 0 {
		return names[i].Address
	}
	return ""
}

// SiteOf is the site of the network that has cluster, if any.
func SiteOf(network *stationv1alpha1.SiteNetwork, cluster string) string {
	for _, site := range network.Spec.Sites {
		if slices.Contains(site.Clusters, cluster) {
			return site.Name
		}
	}
	return ""
}

// HasSite reports whether the network declares the site.
func HasSite(network *stationv1alpha1.SiteNetwork, site string) bool {
	return slices.ContainsFunc(network.Spec.Sites, func(s stationv1alpha1.SiteNetworkSite) bool { return s.Name == site })
}

// DeclaredNode is the network's entry for a cluster's node, if it declares one.
func DeclaredNode(network *stationv1alpha1.SiteNetwork, cluster, node string) (stationv1alpha1.SiteNetworkNode, bool) {
	if i := nodeIndex(network, cluster, node); i >= 0 {
		return network.Spec.Nodes[i], true
	}
	return stationv1alpha1.SiteNetworkNode{}, false
}

func nodeIndex(network *stationv1alpha1.SiteNetwork, cluster, node string) int {
	return slices.IndexFunc(network.Spec.Nodes, func(n stationv1alpha1.SiteNetworkNode) bool { return n.ClusterID == cluster && n.NodeName == node })
}

// Declared is the first tunnel document station-controller published for a node declared with its key, until
// the node is enrolled.
func Declared(network *stationv1alpha1.SiteNetwork, cluster, node string) string {
	for _, entry := range network.Status.Declared {
		if entry.ClusterID == cluster && entry.NodeName == node {
			return entry.Config
		}
	}
	return ""
}

// RemoveNode takes out of the network's nodes the entry of a cluster's node declared with key at address.
func RemoveNode(network *stationv1alpha1.SiteNetwork, cluster, node, key, address string) {
	network.Spec.Nodes = slices.DeleteFunc(network.Spec.Nodes, func(n stationv1alpha1.SiteNetworkNode) bool {
		return n.ClusterID == cluster && n.NodeName == node && n.PublicKey == key && n.Address == address
	})
}

// RemoveClusterFromSite takes the cluster out of the site, and the site away when no cluster is left in it.
func RemoveClusterFromSite(network *stationv1alpha1.SiteNetwork, site, cluster string) {
	i := slices.IndexFunc(network.Spec.Sites, func(s stationv1alpha1.SiteNetworkSite) bool {
		return s.Name == site && slices.Contains(s.Clusters, cluster)
	})
	if i < 0 {
		return
	}
	left := slices.DeleteFunc(network.Spec.Sites[i].Clusters, func(c string) bool { return c == cluster })
	network.Spec.Sites[i].Clusters = left
	if len(left) > 0 {
		return
	}
	network.Spec.Sites = slices.Delete(network.Spec.Sites, i, i+1)
	// A reach to a site that is gone makes the whole SiteNetwork invalid.
	for j := range network.Spec.Sites {
		network.Spec.Sites[j].Reaches = slices.DeleteFunc(network.Spec.Sites[j].Reaches, func(to string) bool { return to == site })
	}
}

// AllocateAddress is the lowest free tunnel address of the pool that neither the SiteNetwork nor others (the node
// admissions', other makings') hold. The pool's first address is the management machine's.
func AllocateAddress(network *stationv1alpha1.SiteNetwork, others []string) (string, error) {
	pool, err := netip.ParsePrefix(network.Spec.Pool)
	if err != nil {
		return "", fmt.Errorf("the SiteNetwork's pool %q: %w", network.Spec.Pool, err)
	}
	taken := append([]string{pool.Masked().Addr().Next().String()}, others...)
	for _, node := range network.Spec.Nodes {
		taken = append(taken, node.Address)
	}
	for _, name := range network.Spec.Names {
		taken = append(taken, name.Address)
	}
	// A node, an admission or a making that has no address yet takes none.
	taken = slices.DeleteFunc(taken, func(address string) bool { return address == "" })
	address, err := stationnetwork.Allocate(network.Spec.Pool, taken)
	if err != nil {
		return "", fmt.Errorf("the SiteNetwork has no free tunnel address: %w", err)
	}
	return address, nil
}

// ChooseSubnets is the first pair of /16 Pod and Service subnets, from 10.200.0.0 on, that overlaps none of taken.
func ChooseSubnets(taken []netip.Prefix) (string, string, error) {
	for second := 200; second+1 < 256; second += 2 {
		pod := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(second), 0, 0}), 16)
		service := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(second + 1), 0, 0}), 16)
		if !slices.ContainsFunc(taken, pod.Overlaps) && !slices.ContainsFunc(taken, service.Overlaps) {
			return pod.String(), service.String(), nil
		}
	}
	return "", "", errors.New("no pair of /16 in 10.200.0.0–10.255.255.255 is free of every cluster's and the machine's networks")
}

// Hub is a hub declared by its key: a machine that reaches Station API only through its tunnel, which other sites dial
// at Endpoint. PrivateAddress is its address on its own network.
type Hub struct{ Cluster, Node, TunnelAddress, PrivateAddress, PublicKey, Endpoint string }

// entry is the SiteNetwork's declaration of the hub. It listens on its tunnel endpoint's port; other sites dial the
// endpoint, and the machines of its own site its private address at that port (a cloud's machines behind one address do
// not reach each other at it). A private endpoint is dialled from its own network alone: its site's, and the sites
// NeighborSites finds there.
func (h Hub) entry() stationv1alpha1.SiteNetworkNode {
	_, port, _ := net.SplitHostPort(h.Endpoint)
	listen, _ := strconv.ParseInt(port, 10, 32)
	entry := stationv1alpha1.SiteNetworkNode{
		ClusterID: h.Cluster, NodeName: h.Node, Role: "Hub", Address: h.TunnelAddress, PublicKey: h.PublicKey, ListenPort: int32(listen),
	}
	if PrivateEndpoint(h.Endpoint) {
		entry.Endpoints = []stationv1alpha1.SiteNetworkEndpoint{{Address: h.Endpoint, Scope: "Site"}}
		return entry
	}
	entry.NodeAddress = h.PrivateAddress
	entry.Endpoints = []stationv1alpha1.SiteNetworkEndpoint{
		{Address: h.Endpoint, Scope: "Public"},
		{Address: net.JoinHostPort(h.PrivateAddress, port), Scope: "Site"},
	}
	return entry
}

// DeclareHub puts the hub's entry in place of an earlier one of the same node, or adds it.
func DeclareHub(network *stationv1alpha1.SiteNetwork, hub Hub) {
	i := nodeIndex(network, hub.Cluster, hub.Node)
	if i < 0 {
		network.Spec.Nodes = append(network.Spec.Nodes, hub.entry())
		return
	}
	network.Spec.Nodes[i] = hub.entry()
}

// PrivateEndpoint reports whether only the endpoint's own network dials it.
func PrivateEndpoint(endpoint string) bool {
	parsed, err := netip.ParseAddrPort(endpoint)
	return err == nil && parsed.Addr().IsPrivate()
}

// NeighborSites names the sites with a hub whose Site-scoped endpoint is in subnet: their machines and those of a
// hub with a private endpoint there dial each other directly.
func NeighborSites(network *stationv1alpha1.SiteNetwork, subnet netip.Prefix) []string {
	var sites []string
	for _, node := range network.Spec.Nodes {
		for _, endpoint := range node.Endpoints {
			address, _ := netip.ParseAddrPort(endpoint.Address)
			if endpoint.Scope != "Site" || !subnet.Contains(address.Addr()) {
				continue
			}
			if site := SiteOf(network, node.ClusterID); site != "" && !slices.Contains(sites, site) {
				sites = append(sites, site)
			}
		}
	}
	return sites
}

// OwnSubnet is the narrowest of routes that holds address, as the precheck read them (machineFacts).
func OwnSubnet(address string, routes []string) netip.Prefix {
	var own netip.Prefix
	parsed, _ := netip.ParseAddr(address)
	for _, route := range routes {
		if prefix, _ := netip.ParsePrefix(route); prefix.Contains(parsed) && prefix.Bits() > own.Bits() {
			own = prefix
		}
	}
	return own
}

// AddReach makes the sites a and b reach each other's Site-scoped endpoints.
func AddReach(network *stationv1alpha1.SiteNetwork, a, b string) {
	for i := range network.Spec.Sites {
		site := &network.Spec.Sites[i]
		to := map[string]string{a: b, b: a}[site.Name]
		if to != "" && !slices.Contains(site.Reaches, to) {
			site.Reaches = append(site.Reaches, to)
		}
	}
}

// TunnelEndpoint is where other sites dial a machine's tunnel: the endpoint given, or its address at port 51820.
func TunnelEndpoint(given, address string) string {
	return cmp.Or(given, net.JoinHostPort(address, "51820"))
}

// ValidTunnelEndpoint is an IPv4 ip:port with a port, as a SiteNetwork endpoint is.
func ValidTunnelEndpoint(endpoint string) bool {
	parsed, err := netip.ParseAddrPort(endpoint)
	return err == nil && parsed.Addr().Is4() && parsed.Port() != 0
}
