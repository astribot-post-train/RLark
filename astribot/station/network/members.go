package network

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// node is a member that takes part, with what it declares checked and parsed.
type node struct {
	Member
	site    Site
	address netip.Addr
	// routable is the address other members use for this node.
	routable netip.Addr
	// endpoints and advertised are the member's Endpoints and Advertise, parsed.
	endpoints  []endpoint
	advertised []advertisement
	// relay is the hub that carries this leaf's traffic to the nodes it has
	// no tunnel to.
	relay *node
}

type endpoint struct {
	address netip.AddrPort
	scope   string
}

// advertisement is a prefix a member announces to sites (every other one when
// it names none), and whether it carries their traffic on to it.
type advertisement struct {
	prefix  netip.Prefix
	sites   []string
	forward bool
}

func (a advertisement) isFor(site string) bool {
	return len(a.sites) == 0 || slices.Contains(a.sites, site)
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
		endpoints, found := parseEndpoints(member)
		if found = append(found, roleProblems(member)...); len(found) > 0 {
			problems[member.ID] = found
			continue
		}
		// A prefix that cannot be advertised is left out; its member takes part.
		advertised, unusable := parseAdvertisements(member)
		if len(unusable) > 0 {
			problems[member.ID] = unusable
		}
		usedAddress[address], usedKey[member.PublicKey] = member.ID, member.ID
		nodes = append(nodes, &node{
			Member: member, site: site, address: address, routable: routable, endpoints: endpoints, advertised: advertised,
		})
	}
	slices.SortFunc(nodes, func(a, b *node) int { return a.address.Compare(b.address) })
	return nodes, nil
}

func parseEndpoints(member Member) (endpoints []endpoint, problems []string) {
	for _, declared := range member.Endpoints {
		address, err := netip.ParseAddrPort(declared.Address)
		if err != nil {
			problems = append(problems, fmt.Sprintf("endpoint %q must be ip:port with scope Public or Site", declared.Address))
			continue
		}
		endpoints = append(endpoints, endpoint{address: address, scope: declared.Scope})
	}
	return endpoints, problems
}

func parseAdvertisements(member Member) (advertised []advertisement, problems []string) {
	for _, declared := range member.Advertise {
		prefix, err := netip.ParsePrefix(declared.CIDR)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() == 0 {
			problem := fmt.Sprintf("advertised prefix %q is not a non-default IPv4 prefix", declared.CIDR)
			if !slices.Contains(problems, problem) { // advertised again to other sites
				problems = append(problems, problem)
			}
			continue
		}
		advertised = append(advertised, advertisement{prefix: prefix.Masked(), sites: declared.Sites, forward: declared.Forward})
	}
	return advertised, problems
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
	dialled := len(member.Endpoints) > 0
	if member.Role == RoleHub {
		if !dialled {
			return []string{"a hub needs at least one endpoint"}
		}
		return nil
	}
	var problems []string
	public := slices.ContainsFunc(member.Endpoints, func(e v1alpha1.SiteNetworkEndpoint) bool { return e.Scope == ScopePublic })
	if member.Relay || public {
		problems = append(problems, "a leaf has no Public endpoint and does not relay")
	}
	if member.ListenPort != 0 && !dialled {
		problems = append(problems, "a leaf without an endpoint has no listenPort: no one dials it, and it dials from a port of its own choosing")
	}
	return problems
}
