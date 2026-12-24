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
// members. Each part is written by one step, in this order: topology (sites),
// allocateAddresses (nodes), then enrollmentMembers, declaredMembers and
// admissionMembers (members); a step reads only the parts before it. compute
// answers from all of them.
type networkPass struct {
	spec    stationv1alpha1.SiteNetworkSpec
	sites   networkSites
	nodes   networkNodes
	members networkMembers
}

// networkSites is what topology reads of the SiteNetwork's sites.
type networkSites struct {
	siteOfCluster map[string]string
	siteDeclared  map[string]bool
}

// networkNodes is what allocateAddresses makes of the declared nodes and the admissions.
type networkNodes struct {
	// declared is the SiteNetwork's node of an ID, or the leaf an admission
	// the SiteNetwork does not declare makes of it.
	declared   map[string]stationv1alpha1.SiteNetworkNode
	admissions map[string]*stationv1alpha1.NodeAdmission
	// holderOf is the node an address is by its admission. A node the SiteNetwork
	// declares at such an address is left out, never let take it from the node that has it.
	holderOf map[string]string
	// noAddress is why an admission has no tunnel address, or its code none.
	noAddress map[string]error
}

// networkMembers are the members, and how each one takes part.
type networkMembers struct {
	list []network.Member
	// enrollmentMembers: every enrollment's answer, and those that are members.
	answerOf     map[string]*stationv1alpha1.NetworkEnrollmentStatus
	enrollmentOf map[string]*stationv1alpha1.NetworkEnrollment
	enrolled     map[string]bool
	// declaredMembers and admissionMembers: members with no enrollment to answer.
	declaredOnly, keyDeclared map[string]bool
	addressTaken              []string
	joining                   map[string]*stationv1alpha1.NodeAdmission
}

func newNetworkMembers() networkMembers {
	return networkMembers{
		answerOf:     map[string]*stationv1alpha1.NetworkEnrollmentStatus{},
		enrollmentOf: map[string]*stationv1alpha1.NetworkEnrollment{},
		enrolled:     map[string]bool{},
		declaredOnly: map[string]bool{},
		keyDeclared:  map[string]bool{},
		joining:      map[string]*stationv1alpha1.NodeAdmission{},
	}
}

// siteOf is the site a node names (the SiteNetwork's entry before its
// admission), or else its cluster's.
func (p *networkPass) siteOf(clusterID, nodeName string) string {
	id := memberID(clusterID, nodeName)
	if site := p.nodes.declared[id].Site; site != "" {
		return site
	}
	if admission := p.nodes.admissions[id]; admission != nil && admission.Spec.Site != "" {
		return admission.Spec.Site
	}
	return p.sites.siteOfCluster[clusterID]
}

// enrollmentMembers answers every enrollment that cannot take part with why,
// and makes a member of every other one.
func (p *networkPass) enrollmentMembers(enrollments []stationv1alpha1.NetworkEnrollment) {
	movedTo := map[string]string{}
	for id, admission := range p.nodes.admissions {
		if admission.Spec.PublicKey != "" && admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined {
			movedTo[admission.Spec.PublicKey] = id
		}
	}
	for i := range enrollments {
		enrollment := &enrollments[i]
		id := memberID(enrollment.Spec.ClusterID, enrollment.Name)
		answer := &stationv1alpha1.NetworkEnrollmentStatus{
			ObservedGeneration: enrollment.Generation, Phase: stationv1alpha1.NetworkEnrollmentRejected, PublicKey: enrollment.Spec.PublicKey,
		}
		p.members.answerOf[id], p.members.enrollmentOf[id] = answer, enrollment
		if p.leftOut(answer, enrollment, id, movedTo[enrollment.Spec.PublicKey]) {
			continue
		}
		node := p.nodes.declared[id]
		// A key the SiteNetwork declares is the operator's and wins over the
		// reported one: declaring a new key rekeys an enrolled node, whose
		// hubs would otherwise only ever know the key it enrolled with.
		answer.PublicKey = cmp.Or(node.PublicKey, answer.PublicKey)
		answer.Role = cmp.Or(node.Role, string(network.RoleLeaf))
		// A node the SiteNetwork declares without an address has its admission's.
		address := node.Address
		if admission := p.nodes.admissions[id]; address == "" && admission != nil {
			address = admission.Status.Address
		}
		if address == "" {
			answer.Reason = "the node has no tunnel address: it needs a node admission, or an address declared in SiteNetwork.spec.nodes"
			continue
		}
		member := nodeMember(id, answer.Site, network.Role(answer.Role), answer.PublicKey, address, node)
		for i := range member.Endpoints {
			if member.Endpoints[i].Address == "" && len(enrollment.Spec.Addresses) > 0 {
				port := cmp.Or(int(node.ListenPort), int(p.spec.ListenPort))
				member.Endpoints[i].Address = net.JoinHostPort(enrollment.Spec.Addresses[0], strconv.Itoa(port))
			}
		}
		member.Uplink = node.Uplink
		p.members.list = append(p.members.list, member)
		p.members.enrolled[id] = true
	}
}

// leftOut says on an enrollment's answer why it cannot take part, if it cannot,
// and otherwise the site it is a member of.
func (p *networkPass) leftOut(
	answer *stationv1alpha1.NetworkEnrollmentStatus, enrollment *stationv1alpha1.NetworkEnrollment, id, movedTo string,
) bool {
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
	answer.Site = p.siteOf(enrollment.Spec.ClusterID, enrollment.Name)
	// A redeemed admission names the machine that now holds this node name; an enrollment with another key is the
	// machine it replaced.
	admission := p.nodes.admissions[id]
	redeemed := admission != nil && admission.Spec.PublicKey != "" && admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined
	replaced := redeemed && admission.Spec.PublicKey != enrollment.Spec.PublicKey
	switch {
	case answer.Site == "":
		answer.Reason = "cluster " + enrollment.Spec.ClusterID + " is not in any site of the SiteNetwork"
	case !p.sites.siteDeclared[answer.Site]:
		answer.Reason = "the node names the site " + answer.Site + ", which the SiteNetwork does not have"
		answer.Site = ""
	case movedTo != "" && movedTo != id:
		// A machine that redeemed an admission elsewhere has moved: the
		// enrollment it left behind, under the same key, no longer speaks for it.
		answer.Reason = "the machine moved to " + movedTo
	case replaced:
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
	for _, node := range p.spec.Nodes {
		id := memberID(node.ClusterID, node.NodeName)
		if node.PublicKey == "" || node.Address == "" || p.members.enrolled[id] {
			continue
		}
		if holder := p.nodes.holderOf[node.Address]; holder != "" && holder != id {
			p.members.addressTaken = append(p.members.addressTaken, fmt.Sprintf("%s is declared at %s, which is %s's", id, node.Address, holder))
			continue
		}
		p.members.declaredOnly[id], p.members.keyDeclared[id] = true, true
		site := p.siteOf(node.ClusterID, node.NodeName)
		p.members.list = append(p.members.list, nodeMember(id, site, network.Role(node.Role), node.PublicKey, node.Address, node))
	}
}
