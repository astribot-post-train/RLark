// Package network derives every node's WireGuard configuration from a declared
// site topology and the set of enrolled nodes. It is pure: no Kubernetes, no
// clock and no I/O, so the same inputs always give the same document.
package network

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"slices"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

type Role string

const (
	// RoleLeaf nodes dial out to hubs, and a relay carries them to the rest. One
	// with a Site-scoped endpoint is dialled by its own site too.
	RoleLeaf Role = "Leaf"
	// RoleHub nodes have at least one endpoint other nodes can dial.
	RoleHub Role = "Hub"
)

const (
	// ScopePublic endpoints are dialable from every site.
	ScopePublic = "Public"
	// ScopeSite endpoints are dialable from the node's own site and from
	// sites that declare it in Reaches.
	ScopeSite = "Site"
)

type Topology struct {
	Pool             string
	MTU              int
	Interface        string
	ListenPort       int
	KeepaliveSeconds int
	Sites            []Site
	// Names are resolved by the members of every site; a site's own follow.
	Names []v1alpha1.SiteNetworkName
}

type Site struct {
	Name string
	// Mesh links the hubs of this site to each other over the tunnel. Leave it
	// false when they reach each other on their NodeAddress.
	Mesh bool
	// Reaches lists the sites whose Site-scoped endpoints this site can dial.
	Reaches []string
	// Relay is the ID of the hub that relays for the leaves of this site.
	// Without it a leaf takes a relay of its own site, or else the first
	// relay it can dial.
	Relay string
	Names []v1alpha1.SiteNetworkName
	// DNS are the site's name servers, for the pods of its members.
	DNS []string
	// LeafUplink is the uplink of the site's leaves that have none of their own.
	LeafUplink *v1alpha1.SiteNetworkUplink
	// LeavesLocalOnly restricts leaves of this site to Site-scoped endpoints;
	// they reach remote sites through the site's relay instead of dialling Public endpoints.
	LeavesLocalOnly bool
	// Discovery has the hubs of the site look for machines that are not nodes
	// yet; DiscoveryFrom is the ID of the node the management plane's
	// station-controller dials from, whose tunnel address becomes RelayFrom.
	Discovery     *Discovery
	DiscoveryFrom string
}

// DiscoveryRelayPort is the TCP port, on a hub's tunnel address, at which the
// hub connects the management plane to a host of its site's discovery ranges.
const DiscoveryRelayPort = 18022

type Member struct {
	// ID is the stable key of the node, "<clusterID>/<nodeName>".
	ID        string
	Site      string
	Role      Role
	PublicKey string
	// Address is the allocated tunnel address, without a prefix length.
	Address string
	// NodeAddress is the one address other nodes use for this node when it is
	// not the tunnel address (a cloud VPC address). Other sites route it
	// through the tunnel; the node's own site reaches it directly.
	NodeAddress string
	// Relay makes a hub carry traffic between the leaves that dial it.
	Relay      bool
	Interface  string
	ListenPort int
	Endpoints  []v1alpha1.SiteNetworkEndpoint
	Advertise  []v1alpha1.SiteNetworkAdvertisement
	Uplink     *v1alpha1.SiteNetworkUplink
}

// The document's types (tunneldoc), under the names this package computes and
// its callers read them by.
type (
	NodeConfig  = tunneldoc.NodeConfig
	Peer        = tunneldoc.Peer
	UplinkRoute = tunneldoc.UplinkRoute
	HostName    = tunneldoc.HostName
	Discovery   = tunneldoc.Discovery
	Forward     = tunneldoc.Forward
)

type Result struct {
	// Configs holds one configuration per member that takes part.
	Configs map[string]NodeConfig
	// Relays names, for every leaf that has one, the hub that relays for it.
	Relays map[string]string
	// Problems are per-member findings that did not stop the computation.
	Problems map[string][]string
	// Unreachable lists ordered pairs "from -> to" with no path at the
	// target's address. Ray needs this list to be empty for a Run's nodes.
	Unreachable []string
}

type node struct {
	Member
	site    Site
	address netip.Addr
	// routable is the address other members use for this node.
	routable netip.Addr
	// relay is the hub that carries this leaf's traffic to the nodes it has
	// no tunnel to.
	relay *node
}

// Compute returns the configuration of every member. An invalid topology is an
// error; an invalid member is skipped and reported in Problems.
func Compute(topology Topology, members []Member) (Result, error) {
	pool, err := netip.ParsePrefix(topology.Pool)
	if err != nil || !pool.Addr().Is4() {
		return Result{}, errors.New("pool must be an IPv4 prefix")
	}
	pool = pool.Masked()
	if topology.MTU < 576 || topology.MTU > 9000 || topology.ListenPort < 1 || topology.ListenPort > 65535 || topology.Interface == "" || topology.KeepaliveSeconds < 1 || topology.KeepaliveSeconds > 3600 {
		return Result{}, errors.New("interface, MTU, listen port and keepalive are required")
	}
	sites := make(map[string]Site, len(topology.Sites))
	for _, site := range topology.Sites {
		if _, exists := sites[site.Name]; exists || site.Name == "" {
			return Result{}, errors.New("site names must be unique and non-empty")
		}
		sites[site.Name] = site
	}
	for _, site := range topology.Sites {
		for _, reached := range site.Reaches {
			if _, ok := sites[reached]; !ok {
				return Result{}, fmt.Errorf("site %q reaches unknown site %q", site.Name, reached)
			}
		}
	}

	result := Result{Configs: map[string]NodeConfig{}, Relays: map[string]string{}, Problems: map[string][]string{}}
	nodes, err := validMembers(pool, sites, members, result.Problems)
	if err != nil {
		return Result{}, err
	}
	assignRelays(nodes, result)
	for _, self := range nodes {
		result.Configs[self.ID] = nodeConfig(self, nodes, topology, pool, result.Problems)
	}
	for _, from := range nodes {
		for _, to := range nodes {
			if from != to && !reaches(result.Configs, nodes, from, to) {
				result.Unreachable = append(result.Unreachable, from.ID+" -> "+to.ID)
			}
		}
	}
	return result, nil
}

// validMembers are the members that can take part, lowest tunnel address
// first; each one that cannot is reported in problems.
func validMembers(pool netip.Prefix, sites map[string]Site, members []Member, problems map[string][]string) ([]*node, error) {
	nodes := make([]*node, 0, len(members))
	usedAddress, usedKey, usedID := map[netip.Addr]string{}, map[string]string{}, map[string]bool{}
	for _, member := range members {
		if member.ID == "" || usedID[member.ID] {
			return nil, errors.New("member IDs must be unique and non-empty")
		}
		usedID[member.ID] = true
		site, declared := sites[member.Site]
		if !declared {
			problems[member.ID] = []string{fmt.Sprintf("site %q is not declared", member.Site)}
			continue
		}
		address, routable, err := memberAddresses(pool, member, usedAddress, usedKey)
		if err != nil {
			problems[member.ID] = []string{err.Error()}
			continue
		}
		if found := roleProblems(member); len(found) > 0 {
			problems[member.ID] = found
			continue
		}
		usedAddress[address], usedKey[member.PublicKey] = member.ID, member.ID
		nodes = append(nodes, &node{Member: member, site: site, address: address, routable: routable})
	}
	slices.SortFunc(nodes, func(a, b *node) int { return a.address.Compare(b.address) })
	return nodes, nil
}

// memberAddresses are a member's tunnel address and the address other members
// use for it, unless one is not usable or its address or key is another's.
func memberAddresses(pool netip.Prefix, member Member, usedAddress map[netip.Addr]string, usedKey map[string]string) (address, routable netip.Addr, err error) {
	address, err = netip.ParseAddr(member.Address)
	if err != nil || !pool.Contains(address) {
		return address, routable, fmt.Errorf("address %q is not in pool %s", member.Address, pool)
	}
	if other, taken := usedAddress[address]; taken {
		return address, routable, fmt.Errorf("address %s is already used by %s", address, other)
	}
	if member.PublicKey == "" {
		return address, routable, errors.New("no public key")
	}
	if other, taken := usedKey[member.PublicKey]; taken {
		return address, routable, fmt.Errorf("public key is already used by %s", other)
	}
	if member.NodeAddress == "" {
		return address, address, nil
	}
	routable, err = netip.ParseAddr(member.NodeAddress)
	if err != nil || !routable.Is4() || pool.Contains(routable) {
		return address, routable, fmt.Errorf("node address %q must be an IPv4 address outside the pool", member.NodeAddress)
	}
	return address, routable, nil
}

// roleProblems are what a member declares that its role does not allow.
func roleProblems(member Member) []string {
	if member.Role != RoleHub && member.Role != RoleLeaf {
		return []string{"role must be Hub or Leaf"}
	}
	var problems []string
	for _, endpoint := range member.Endpoints {
		if _, err := netip.ParseAddrPort(endpoint.Address); err != nil || (endpoint.Scope != ScopePublic && endpoint.Scope != ScopeSite) {
			problems = append(problems, fmt.Sprintf("endpoint %q must be ip:port with scope Public or Site", endpoint.Address))
		}
	}
	if member.Role == RoleLeaf && (member.Relay || slices.ContainsFunc(member.Endpoints, func(e v1alpha1.SiteNetworkEndpoint) bool { return e.Scope == ScopePublic })) {
		problems = append(problems, "a leaf has no Public endpoint and does not relay")
	}
	if member.Role == RoleLeaf && member.ListenPort != 0 && len(member.Endpoints) == 0 {
		problems = append(problems, "a leaf without an endpoint has no listenPort: no one dials it, and it dials from a port of its own choosing")
	}
	if member.Role == RoleHub && len(member.Endpoints) == 0 {
		problems = append(problems, "a hub needs at least one endpoint")
	}
	return problems
}

// assignRelays gives every leaf its relay. Two peers cannot own the same
// prefix, so it has at most one.
func assignRelays(nodes []*node, result Result) {
	for _, leaf := range nodes {
		if leaf.Role != RoleLeaf {
			continue
		}
		leaf.relay = relayOf(leaf, nodes)
		if leaf.relay != nil {
			result.Relays[leaf.ID] = leaf.relay.ID
		} else if leaf.site.Relay != "" {
			// A relay the site names and the leaf cannot use is said, not
			// replaced: which hub carries a site's leaves is the declaration's.
			result.Problems[leaf.ID] = append(result.Problems[leaf.ID], "the site's relay "+leaf.site.Relay+" is not a relaying hub this leaf can dial")
		}
	}
}

// relayOf is the relay the leaf's site names, or else the first relay of the
// leaf's own site, or else the first of any; nodes are in address order.
func relayOf(leaf *node, nodes []*node) *node {
	var first *node
	for _, hub := range nodes {
		if !hub.Relay || !dialable(leaf, hub) {
			continue
		}
		if leaf.site.Relay != "" {
			if hub.ID == leaf.site.Relay {
				return hub
			}
			continue
		}
		if hub.Site == leaf.Site {
			return hub
		}
		if first == nil {
			first = hub
		}
	}
	return first
}

// nodeConfig is the document of one member.
func nodeConfig(self *node, nodes []*node, topology Topology, pool netip.Prefix, problems map[string][]string) NodeConfig {
	// A leaf's packets leave through address translators, and the entry
	// one keeps for a source port can outlive a restart of the leaf and
	// stop carrying the answers. A leaf no one dials therefore has no port
	// of its own (0): its gateway takes a new one with every boot and
	// whenever a hub stops answering.
	port := cmp.Or(self.ListenPort, topology.ListenPort)
	if self.Role == RoleLeaf && len(self.Endpoints) == 0 {
		port = 0
	}
	config := NodeConfig{
		Interface: cmp.Or(self.Interface, topology.Interface), Address: self.address.String() + "/32",
		ListenPort: port, MTU: topology.MTU,
		DNS:       self.site.DNS,
		Discovery: discoveryOf(self, nodes, problems), Forwards: forwards(self, nodes),
	}
	for _, name := range slices.Concat(topology.Names, self.site.Names) {
		config.Names = append(config.Names, HostName(name))
	}
	var dialed []netip.Addr
	config.Peers, config.Routes, dialed = peersOf(self, nodes, topology.KeepaliveSeconds, pool, problems)
	config.UplinkRoutes = uplinkRoutes(self, dialed)
	return config
}

// discoveryOf is what a hub of a site with discovery looks for. Without the
// node it relays for, it would relay for anyone or no one: it does not look either.
func discoveryOf(self *node, nodes []*node, problems map[string][]string) *Discovery {
	if self.Role != RoleHub || self.site.Discovery == nil {
		return nil
	}
	from := slices.IndexFunc(nodes, func(member *node) bool { return member.ID == self.site.DiscoveryFrom })
	if from < 0 {
		problems[self.ID] = append(problems[self.ID], "the site's discovery is from "+self.site.DiscoveryFrom+", which is not a member of the network")
		return nil
	}
	discovery := *self.site.Discovery
	discovery.RelayFrom = nodes[from].address.String()
	return &discovery
}

// peersOf are the members self shares a tunnel with, each with the prefixes it
// carries, all of those prefixes, and the addresses self dials.
func peersOf(self *node, nodes []*node, keepaliveSeconds int, pool netip.Prefix, problems map[string][]string) (peers []Peer, routes []string, dialed []netip.Addr) {
	peers, routes = []Peer{}, []string{}
	var offered [][]netip.Prefix // of each peer
	for _, other := range nodes {
		if other == self || !dialable(self, other) {
			continue
		}
		peer := Peer{PublicKey: other.PublicKey}
		if endpoint, ok := dial(self, other); ok {
			peer.Endpoint, peer.KeepaliveSeconds = endpoint.String(), keepaliveSeconds
			dialed = append(dialed, endpoint.Addr())
		}
		peers, offered = append(peers, peer), append(offered, carried(self, other, nodes, pool, problems))
	}
	// Which prefixes a peer gets depends on the endpoints of all of them.
	owned := map[netip.Prefix]bool{}
	for i := range peers {
		for _, prefix := range offered[i] {
			if slices.ContainsFunc(dialed, prefix.Contains) {
				problems[self.ID] = append(problems[self.ID], fmt.Sprintf("prefix %s would route a dialled endpoint into the tunnel; dropped", prefix))
				continue
			}
			if owned[prefix] {
				problems[self.ID] = append(problems[self.ID], fmt.Sprintf("prefix %s is offered by more than one peer; kept the first", prefix))
				continue
			}
			owned[prefix] = true
			peers[i].AllowedIPs = append(peers[i].AllowedIPs, prefix.String())
			routes = append(routes, prefix.String())
		}
	}
	return peers, routes, dialed
}

// Allocate returns the lowest free host address of the pool.
func Allocate(pool string, taken []string) (string, error) {
	prefix, err := netip.ParsePrefix(pool)
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() > 30 {
		return "", fmt.Errorf("pool must be an IPv4 prefix of at most /30")
	}
	prefix = prefix.Masked()
	used := make(map[netip.Addr]bool, len(taken))
	for _, value := range taken {
		address, err := netip.ParseAddr(value)
		if err != nil {
			return "", fmt.Errorf("allocated address %q is invalid", value)
		}
		used[address] = true
	}
	for address := prefix.Addr().Next(); prefix.Contains(address.Next()); address = address.Next() {
		if !used[address] {
			return address.String(), nil
		}
	}
	return "", fmt.Errorf("pool %s is exhausted", prefix)
}
