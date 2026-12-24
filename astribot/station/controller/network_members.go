package controller

import (
	"cmp"
	"fmt"
	"net"
	"slices"
	"strconv"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network"
)

// networkPass is what one reconcile knows of the network while it builds the
// members. topology says the sites; allocateAddresses the declared and admitted
// nodes; then enrollmentMembers, declaredMembers and admissionMembers, in this
// order, make members of the nodes, and compute answers from all of it.
type networkPass struct {
	spec  stationv1alpha1.SiteNetworkSpec
	sites networkSites
	// nodes are by member ID.
	nodes map[string]*networkNode
	// holderOf is the node an address is by its admission. A node the SiteNetwork
	// declares at such an address is left out (addressTaken), never let take it from the node that has it.
	holderOf     map[string]string
	addressTaken []string
	members      []network.Member
	// joinTunnels are, by member ID, the tunnels codes are redeemed through, each with the node its code is of.
	joinTunnels map[string]*networkNode
}

// networkSites is what topology reads of the SiteNetwork's sites.
type networkSites struct {
	siteOfCluster map[string]string
	siteDeclared  map[string]bool
}

// networkNode is what the SiteNetwork, an admission and an enrollment say of one node, each as far as there is one.
type networkNode struct {
	// declared is the SiteNetwork's node, or the leaf an admission of a node it does not declare makes of it.
	declared  stationv1alpha1.SiteNetworkNode
	admission *stationv1alpha1.NodeAdmission
	// noAddress is why the admission has no tunnel address, or its code none.
	noAddress  error
	enrollment *stationv1alpha1.NetworkEnrollment
	answer     *stationv1alpha1.NetworkEnrollmentStatus
	membership membership
	// computed is an admitted member's document, and joinConfig that of its code's tunnel.
	computed   stationv1alpha1.NodeAdmissionStatus
	joinConfig string
}

// membership is what makes a node a member; only one that enrolled has an enrollment to answer.
type membership int

const (
	notMember membership = iota
	enrolledMember
	declaredMember // by its key in the SiteNetwork
	admittedMember // by the key its admission was redeemed with
)

// node is the node of a member ID, one nothing is known of yet when there is none.
func (p *networkPass) node(id string) *networkNode {
	if p.nodes[id] == nil {
		p.nodes[id] = &networkNode{}
	}
	return p.nodes[id]
}

// siteOf is the site a node names (the SiteNetwork's entry before its
// admission), or else its cluster's.
func (p *networkPass) siteOf(clusterID string, node *networkNode) string {
	if node.declared.Site != "" {
		return node.declared.Site
	}
	if node.admission != nil && node.admission.Spec.Site != "" {
		return node.admission.Spec.Site
	}
	return p.sites.siteOfCluster[clusterID]
}

// enrollmentMembers answers every enrollment that cannot take part with why,
// and makes a member of every other one.
func (p *networkPass) enrollmentMembers(enrollments []stationv1alpha1.NetworkEnrollment) {
	movedTo := map[string]string{}
	for id, node := range p.nodes {
		if node.redeemed() {
			movedTo[node.admission.Spec.PublicKey] = id
		}
	}
	for i := range enrollments {
		enrollment := &enrollments[i]
		id := memberID(enrollment.Spec.ClusterID, enrollment.Name)
		answer := &stationv1alpha1.NetworkEnrollmentStatus{
			ObservedGeneration: enrollment.Generation, Phase: stationv1alpha1.NetworkEnrollmentRejected, PublicKey: enrollment.Spec.PublicKey,
		}
		node := p.node(id)
		node.enrollment, node.answer = enrollment, answer
		if p.leftOut(node, id, movedTo[enrollment.Spec.PublicKey]) {
			continue
		}
		declared := node.declared
		// A key the SiteNetwork declares is the operator's and wins over the
		// reported one: declaring a new key rekeys an enrolled node, whose
		// hubs would otherwise only ever know the key it enrolled with.
		answer.PublicKey = cmp.Or(declared.PublicKey, answer.PublicKey)
		answer.Role = cmp.Or(declared.Role, string(network.RoleLeaf))
		// A node the SiteNetwork declares without an address has its admission's.
		address := declared.Address
		if address == "" && node.admission != nil {
			address = node.admission.Status.Address
		}
		if address == "" {
			answer.Reason = "the node has no tunnel address: it needs a node admission, or an address declared in SiteNetwork.spec.nodes"
			continue
		}
		member := nodeMember(id, answer.Site, network.Role(answer.Role), answer.PublicKey, address, declared)
		for i := range member.Endpoints {
			if member.Endpoints[i].Address == "" && len(enrollment.Spec.Addresses) > 0 {
				port := cmp.Or(int(declared.ListenPort), int(p.spec.ListenPort))
				member.Endpoints[i].Address = net.JoinHostPort(enrollment.Spec.Addresses[0], strconv.Itoa(port))
			}
		}
		member.Uplink = declared.Uplink
		p.members = append(p.members, member)
		node.membership = enrolledMember
	}
}

// redeemed says whether a machine that has yet to join redeemed the node's admission: it now holds the node's name.
func (n *networkNode) redeemed() bool {
	return n.admission != nil && n.admission.Spec.PublicKey != "" && n.admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined
}

// leftOut says on an enrollment's answer why it cannot take part, if it cannot,
// and otherwise the site it is a member of. movedTo is the node its machine redeemed an admission of, if it did.
func (p *networkPass) leftOut(node *networkNode, id, movedTo string) bool {
	enrollment, answer := node.enrollment, node.answer
	switch {
	case enrollment.Spec.Retired:
		answer.Reason = "the node was removed; a machine admitted under the name takes the record over"
		return true
	case nodeState(enrollment) == stationv1alpha1.NodeStateConflict:
		answer.Reason = "the Node of this name has another UID than the record and no admission let it in: " +
			"delete the record and it registers again"
		return true
	case enrollment.Spec.PublicKey == "":
		// A node with no key is recorded and is no member of the tunnel.
		answer.Phase, answer.Reason = stationv1alpha1.NetworkEnrollmentPending, "the node has not reported a public key"
		return true
	}
	answer.Site = p.siteOf(enrollment.Spec.ClusterID, node)
	switch {
	case answer.Site == "":
		answer.Reason = "cluster " + enrollment.Spec.ClusterID + " is not in any site of the SiteNetwork"
	case !p.sites.siteDeclared[answer.Site]:
		answer.Reason = "the node names the site " + answer.Site + ", which the SiteNetwork does not have"
		answer.Site = ""
	case movedTo != "" && movedTo != id:
		// The enrollment the machine left behind, under the same key, no longer speaks for it.
		answer.Reason = "the machine moved to " + movedTo
	case node.redeemed() && node.admission.Spec.PublicKey != enrollment.Spec.PublicKey:
		answer.Reason = "superseded by the machine admitted under this node name"
	default:
		return false
	}
	return true
}

// nodeMember is the member a node of the SiteNetwork is, with its endpoints and advertisements as declared.
func nodeMember(id, site string, role network.Role, publicKey, address string, node stationv1alpha1.SiteNetworkNode) network.Member {
	return network.Member{
		ID: id, Site: site, Role: role, Relay: node.Relay, PublicKey: publicKey,
		Address: address, NodeAddress: node.NodeAddress, Interface: node.Interface, ListenPort: int(node.ListenPort),
		// enrollmentMembers fills in the address of an endpoint that declares none.
		Endpoints: slices.Clone(node.Endpoints), Advertise: node.Advertise,
	}
}

// declaredMembers: a declared node with a key takes part before it can enroll:
// its peers must know it for its tunnel, and with it its path to Station API,
// to exist. Its own document is published in the SiteNetwork's status (Declared).
func (p *networkPass) declaredMembers() {
	for _, declared := range p.spec.Nodes {
		id := memberID(declared.ClusterID, declared.NodeName)
		node := p.node(id)
		if declared.PublicKey == "" || declared.Address == "" || node.membership == enrolledMember {
			continue
		}
		if holder := p.holderOf[declared.Address]; holder != "" && holder != id {
			p.addressTaken = append(p.addressTaken, fmt.Sprintf("%s is declared at %s, which is %s's", id, declared.Address, holder))
			continue
		}
		node.membership = declaredMember
		site := p.siteOf(declared.ClusterID, node)
		p.members = append(p.members, nodeMember(id, site, network.Role(declared.Role), declared.PublicKey, declared.Address, declared))
	}
}
