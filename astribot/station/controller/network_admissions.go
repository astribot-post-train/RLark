package controller

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// allocateAddresses gives every admission its tunnel address, durable in its
// own status before anything uses it. An admission is the declaration of a
// node that joins by a one-time code. holderOf is the node each address is of
// by the admissions there were.
func (r *NetworkReconciler) allocateAddresses(
	ctx context.Context, p *networkPass, admissions []stationv1alpha1.NodeAdmission,
) (holderOf map[string]string, err error) {
	taken, holderOf := p.takenAddresses(admissions)
	// allocate is the address there is, or the next free one of the pool; with none left it says so of the node.
	allocate := func(node *networkNode, address string) string {
		if address != "" {
			return address
		}
		free, err := network.Allocate(p.spec.Pool, taken)
		if err != nil {
			node.noAddress = err
			return ""
		}
		taken = append(taken, free)
		return free
	}
	for i := range admissions {
		admission := &admissions[i]
		node := p.node(admissionID(admission))
		// A node the SiteNetwork declares stays as declared there: its admission only lets a machine in under
		// that declaration, and has its address where that has none.
		address := allocate(node, cmp.Or(node.declared.Address, admission.Spec.Address, admission.Status.Address))
		joinAddress := admission.Status.JoinAddress
		if r.joins(admission) {
			joinAddress = allocate(node, joinAddress)
		}
		if admission.Status.Address != address || admission.Status.JoinAddress != joinAddress {
			admission.Status.Address, admission.Status.JoinAddress = address, joinAddress
			if err := r.Client.Status().Update(ctx, admission); err != nil {
				return nil, fmt.Errorf("record the address of NodeAdmission %s/%s: %w", admission.Namespace, admission.Name, err)
			}
		}
		node.admission = admission
		if inSpec := node.declared.NodeName != ""; !inSpec {
			node.declared = stationv1alpha1.SiteNetworkNode{
				ClusterID: admission.Spec.ClusterID, NodeName: admission.Name, Role: string(network.RoleLeaf),
				Uplink: admission.Spec.Uplink, Site: admission.Spec.Site,
			}
		}
		node.declared.Address = address
	}
	return holderOf, nil
}

// takenAddresses notes the declared nodes, and answers every address nobody else may get and whose the admissions' are.
func (p *networkPass) takenAddresses(admissions []stationv1alpha1.NodeAdmission) (taken []string, holderOf map[string]string) {
	holderOf = map[string]string{}
	for _, declared := range p.spec.Nodes {
		p.node(memberID(declared.ClusterID, declared.NodeName)).declared = declared
		if declared.Address != "" {
			taken = append(taken, declared.Address)
		}
	}
	// The control plane of a cluster whose machine has yet to join holds its address by its name alone.
	for _, name := range p.spec.Names {
		taken = append(taken, name.Address)
	}
	for i := range admissions {
		admission := &admissions[i]
		if address := cmp.Or(admission.Spec.Address, admission.Status.Address); address != "" {
			taken = append(taken, address)
			holderOf[address] = admissionID(admission)
		}
		if admission.Status.JoinAddress != "" {
			taken = append(taken, admission.Status.JoinAddress)
		}
	}
	return taken, holderOf
}

// admissionMembers: a redeemed admission takes part as a leaf until the node
// has enrolled under its own identity; the admission then only declares the
// node. The tunnel a machine redeems its code through, when it has no other
// way to Station API, is a leaf of its site at an address of its own, beside
// the node's, which goes on answering while the machine's own key spreads.
func (r *NetworkReconciler) admissionMembers(p *networkPass) {
	for id, node := range p.nodes {
		admission := node.admission
		if admission == nil {
			continue
		}
		site := p.siteOf(admission.Spec.ClusterID, node)
		if !p.sites.siteDeclared[site] {
			continue
		}
		if admission.Spec.PublicKey != "" && node.membership == notMember {
			node.membership = admittedMember
			p.members = append(p.members, network.Member{
				ID: id, Site: site, Role: network.RoleLeaf, PublicKey: admission.Spec.PublicKey,
				Address: admission.Status.Address, ListenPort: int(node.declared.ListenPort), Uplink: node.declared.Uplink,
			})
		}
		if r.joins(admission) && admission.Status.JoinAddress != "" {
			p.joinTunnels[id+joinMember] = node
			p.members = append(p.members, network.Member{
				ID: id + joinMember, Site: site, Role: network.RoleLeaf, PublicKey: admission.Spec.JoinKey, Address: admission.Status.JoinAddress,
			})
		}
	}
}

// answerAdmissions writes every admission's answer: its address, and where
// its redemption and join stand.
func (r *NetworkReconciler) answerAdmissions(ctx context.Context, p *networkPass, now time.Time) error {
	for _, node := range p.nodes {
		admission := node.admission
		if admission == nil {
			continue
		}
		answer := p.redemption(node, now)
		if answer.Phase != stationv1alpha1.NodeAdmissionJoined {
			answer.JoinConfig = node.joinConfig
			if r.joins(admission) {
				answer.JoinAddress = admission.Status.JoinAddress
			}
		}
		if reflect.DeepEqual(answer, admission.Status) {
			continue
		}
		admission.Status = answer
		if err := r.Client.Status().Update(ctx, admission); err != nil {
			return fmt.Errorf("answer NodeAdmission %s/%s: %w", admission.Namespace, admission.Name, err)
		}
	}
	return nil
}

// joinState is where a machine stands between its code and being the node.
type joinState int

const (
	joinOpen         joinState = iota // the code can be redeemed
	joinExpired                       // the code was not redeemed in time
	joinUnconfigured                  // redeemed, and the SiteNetwork has no document for the machine
	joinUnderway                      // the machine has its document and is not enrolled yet
	joinAgain                         // the machine is this node already and joins again (rejoinedNodeUID)
	joinDone
)

var phaseOfJoin = map[joinState]stationv1alpha1.NodeAdmissionPhase{
	joinOpen:         stationv1alpha1.NodeAdmissionPending,
	joinExpired:      stationv1alpha1.NodeAdmissionExpired,
	joinUnconfigured: stationv1alpha1.NodeAdmissionRedeemed,
	joinUnderway:     stationv1alpha1.NodeAdmissionRedeemed,
	joinAgain:        stationv1alpha1.NodeAdmissionRedeemed,
	joinDone:         stationv1alpha1.NodeAdmissionJoined,
}

// redemptionAnswered says whether the admission's status is of its present redemption, not of an earlier one.
func redemptionAnswered(admission *stationv1alpha1.NodeAdmission) bool {
	return admission.Spec.RedeemedAt.Equal(admission.Status.RedeemedAt)
}

func (n *networkNode) joinState(rejoins string, now time.Time) joinState {
	redeemed := n.admission.Spec.PublicKey != ""
	isNode := n.membership == enrolledMember || n.admission.Status.Phase == stationv1alpha1.NodeAdmissionJoined
	switch {
	case rejoins != "":
		return joinAgain
	case redeemed && isNode:
		return joinDone
	case n.computed.Config != "": // redeemed, or declared with its key
		return joinUnderway
	case redeemed:
		return joinUnconfigured
	case !now.Before(n.admission.Spec.ExpiresAt.Time):
		return joinExpired
	}
	return joinOpen
}

// redemption says where the code's redemption and the machine's join stand,
// with the node's document as compute answered it until it has joined.
func (p *networkPass) redemption(node *networkNode, now time.Time) stationv1alpha1.NodeAdmissionStatus {
	admission, answer, rejoins := node.admission, node.computed, node.rejoinedNodeUID()
	state := node.joinState(rejoins, now)
	switch {
	case state == joinDone:
		answer = stationv1alpha1.NodeAdmissionStatus{}
	case state == joinAgain && node.membership == enrolledMember: // it keeps the document it has
		answer.Config, answer.ConfigHash, answer.PublicKey = node.answer.Config, node.answer.ConfigHash, admission.Spec.PublicKey
	}
	answer.ObservedGeneration, answer.Address = admission.Generation, admission.Status.Address
	answer.Phase, answer.Reason, answer.RejoinsNodeUID = phaseOfJoin[state], p.joinReason(node, state), rejoins
	if admission.Spec.PublicKey != "" {
		answer.RedeemedAt = admission.Spec.RedeemedAt
	}
	return answer
}

// joinReason says what keeps the machine from being a node; the first that holds is said.
func (p *networkPass) joinReason(node *networkNode, state joinState) string {
	site := p.siteOf(node.admission.Spec.ClusterID, node)
	switch {
	case node.noAddress != nil:
		return "no tunnel address: " + node.noAddress.Error()
	case state == joinDone:
		return ""
	case site != "" && !p.sites.siteDeclared[site]:
		// A machine admitted into a site nothing declares never gets as far
		// as an enrollment that could be rejected: its admission says it.
		return unknownSite(site)
	case state == joinUnconfigured:
		return "the node is not configurable in the current SiteNetwork"
	case state == joinUnderway, state == joinAgain:
		return joinStep(node.admission, node.enrollment)
	}
	return ""
}

// rejoinedNodeUID is the Node UID of a machine that joins again as the node it
// already is, with the key it is enrolled with: its cluster has a new control
// plane. It is seen once, when the redemption is first answered, and holds
// until the node has enrolled under another UID. Until then the admission
// answers with the configuration the machine has and keeps it among its peers.
func (n *networkNode) rejoinedNodeUID() string {
	key := n.admission.Spec.PublicKey
	if key == "" {
		return ""
	}
	enrolled := "" // the Node UID the key is enrolled under
	if n.enrollment != nil && n.enrollment.Spec.PublicKey == key {
		enrolled = n.enrollment.Spec.NodeUID
	}
	rejoins := n.admission.Status.RejoinsNodeUID
	enrolledAnew := n.membership == enrolledMember && enrolled != "" && enrolled != rejoins
	switch {
	case !redemptionAnswered(n.admission):
		return enrolled
	case enrolledAnew:
		return ""
	}
	return rejoins
}

// joinMember ends the member ID of the tunnel a code is redeemed through.
const joinMember = "/join"

// joins says whether a machine may redeem the admission's code through a tunnel of the code's own (JoinKey): while
// the code is open, and once a machine has redeemed it until that machine is a node.
func (r *NetworkReconciler) joins(admission *stationv1alpha1.NodeAdmission) bool {
	if admission.Spec.JoinKey == "" {
		return false
	}
	if redeemed := admission.Spec.PublicKey != ""; !redeemed {
		return r.Now().Before(admission.Spec.ExpiresAt.Time)
	}
	return !redemptionAnswered(admission) || admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined
}

// joinStep says where the join of a redeemed admission that has its tunnel
// stands, from what the management plane holds of it: a code the console
// shows in its language, and the details in English.
func joinStep(admission *stationv1alpha1.NodeAdmission, enrollment *stationv1alpha1.NetworkEnrollment) string {
	if admission.Spec.Labels[stationv1alpha1.RobotHolderLabel] == stationv1alpha1.RobotHeldVendor {
		return "" // it has its tunnel, which is all it is to have while its vendor holds it
	}
	token, _ := time.Parse(time.RFC3339, admission.Annotations[stationv1alpha1.JoinTokenIssuedAnnotation])
	if token.IsZero() || admission.Spec.RedeemedAt != nil && token.Before(admission.Spec.RedeemedAt.Time) {
		return "JoinTokenNotFetched: the machine has its tunnel configuration and has not come back for its join token: " +
			"the installer on it is not running, or cannot reach Station API"
	}
	if enrollment == nil || enrollment.Status.Observation == nil || enrollment.Status.Observation.ReportedAt.Time.Before(token) {
		return "NodeNotReported: a join token was issued at " + token.UTC().Format(time.RFC3339) +
			" and no node reported under this name: kubeadm join failed, " +
			"or the node's station-agent did not start (see the install output; an SSH join logs to /var/log/rlark-join.log on the machine)"
	}
	return enrollmentStep(enrollment)
}

// enrollmentStep is the join's step once the node has reported: what keeps its record from passing to it, or its
// tunnel from being enrolled.
func enrollmentStep(enrollment *stationv1alpha1.NetworkEnrollment) string {
	reportedUID, status := enrollment.Status.Observation.NodeUID, &enrollment.Status
	switch {
	case reportedUID != enrollment.Spec.NodeUID:
		return "NodeRecordOfEarlierNode: the node reported (UID " + reportedUID + "); " +
			"the station node record is still of the name's earlier Node" + identityRefusal(status.Node)
	case enrollment.Spec.Retired:
		return "NodeRecordRetired: the node reported, but it was removed and its station node record is retired: " +
			"a new admission restores the record"
	case status.Phase != stationv1alpha1.NetworkEnrollmentEnrolled && status.Reason != "":
		return "TunnelNotEnrolled: the node reported; its tunnel enrollment has not passed: " + status.Reason
	}
	return "TunnelEnrolling: the node reported; it is to enroll its tunnel under its own identity"
}

// identityRefusal ends a step with why the node reconciler does not let the reporting Node in, if it said so.
func identityRefusal(node *stationv1alpha1.NetworkEnrollmentNode) string {
	if node == nil {
		return ""
	}
	matched := apimeta.FindStatusCondition(node.Conditions, "IdentityMatched")
	if matched == nil || matched.Status != metav1.ConditionFalse {
		return ""
	}
	return ": " + matched.Message
}
