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
// node that joins by a one-time code.
func (r *NetworkReconciler) allocateAddresses(
	ctx context.Context, spec stationv1alpha1.SiteNetworkSpec, admissionList []stationv1alpha1.NodeAdmission,
) (networkNodes, error) {
	nodes := networkNodes{
		declared: map[string]stationv1alpha1.SiteNetworkNode{}, admissions: map[string]*stationv1alpha1.NodeAdmission{},
		holderOf: map[string]string{}, noAddress: map[string]error{},
	}
	taken := nodes.takenAddresses(spec, admissionList)
	// allocate is the address there is, or the next free one of the pool; with none left it says so of the admission.
	allocate := func(id, address string) string {
		if address != "" {
			return address
		}
		free, err := network.Allocate(spec.Pool, taken)
		if err != nil {
			nodes.noAddress[id] = err
			return ""
		}
		taken = append(taken, free)
		return free
	}
	for i := range admissionList {
		admission := &admissionList[i]
		id := memberID(admission.Spec.ClusterID, admission.Name)
		// A node the SiteNetwork declares stays as declared there: its
		// admission only lets a machine in under that declaration.
		node, inSpec := nodes.declared[id]
		address := allocate(id, cmp.Or(node.Address, admission.Spec.Address, admission.Status.Address))
		joinAddress := admission.Status.JoinAddress
		if r.joins(admission) {
			joinAddress = allocate(id, joinAddress)
		}
		if admission.Status.Address != address || admission.Status.JoinAddress != joinAddress {
			admission.Status.Address, admission.Status.JoinAddress = address, joinAddress
			if err := r.client.Status().Update(ctx, admission); err != nil {
				return networkNodes{}, fmt.Errorf("record the address of NodeAdmission %s/%s: %w", admission.Namespace, admission.Name, err)
			}
		}
		nodes.admissions[id] = admission
		if !inSpec {
			nodes.declared[id] = stationv1alpha1.SiteNetworkNode{
				ClusterID: admission.Spec.ClusterID, NodeName: admission.Name, Role: string(network.RoleLeaf),
				Address: address, Uplink: admission.Spec.Uplink, Site: admission.Spec.Site,
			}
		}
	}
	return nodes, nil
}

// takenAddresses notes the declared nodes and who holds which address, and answers every address nobody else may get.
func (n *networkNodes) takenAddresses(spec stationv1alpha1.SiteNetworkSpec, admissions []stationv1alpha1.NodeAdmission) []string {
	var taken []string
	for _, node := range spec.Nodes {
		n.declared[memberID(node.ClusterID, node.NodeName)] = node
		if node.Address != "" {
			taken = append(taken, node.Address)
		}
	}
	// The control plane of a cluster whose machine has yet to join holds its address by its name alone.
	for _, name := range spec.Names {
		taken = append(taken, name.Address)
	}
	for i := range admissions {
		admission := &admissions[i]
		if address := cmp.Or(admission.Spec.Address, admission.Status.Address); address != "" {
			taken = append(taken, address)
			n.holderOf[address] = memberID(admission.Spec.ClusterID, admission.Name)
		}
		if admission.Status.JoinAddress != "" {
			taken = append(taken, admission.Status.JoinAddress)
		}
	}
	return taken
}

// admissionMembers: a redeemed admission takes part as a leaf until the node
// has enrolled under its own identity; the admission then only declares the
// node. The tunnel a machine redeems its code through, when it has no other
// way to Station API, is a leaf of its site at an address of its own, beside
// the node's, which goes on answering while the machine's own key spreads.
func (r *NetworkReconciler) admissionMembers(p *networkPass) {
	for id, admission := range p.nodes.admissions {
		site := p.siteOf(admission.Spec.ClusterID, admission.Name)
		if !p.sites.siteDeclared[site] {
			continue
		}
		if admission.Spec.PublicKey != "" && !p.members.enrolled[id] && !p.members.declaredOnly[id] {
			node := p.nodes.declared[id]
			p.members.declaredOnly[id] = true
			p.members.list = append(p.members.list, network.Member{
				ID: id, Site: site, Role: network.RoleLeaf, PublicKey: admission.Spec.PublicKey,
				Address: admission.Status.Address, ListenPort: int(node.ListenPort), Uplink: node.Uplink,
			})
		}
		if r.joins(admission) && admission.Status.JoinAddress != "" {
			p.members.joining[id+joinMember], p.members.declaredOnly[id+joinMember] = admission, true
			p.members.list = append(p.members.list, network.Member{
				ID: id + joinMember, Site: site, Role: network.RoleLeaf, PublicKey: admission.Spec.JoinKey, Address: admission.Status.JoinAddress,
			})
		}
	}
}

// answerAdmissions writes every admission's answer: its address, and where
// its redemption and join stand.
func (r *NetworkReconciler) answerAdmissions(ctx context.Context, p *networkPass, answers networkAnswers) error {
	now := r.now()
	for id, admission := range p.nodes.admissions {
		answer := p.redemption(id, admission, answers.admitted[id], now)
		if answer.Phase != stationv1alpha1.NodeAdmissionJoined {
			answer.JoinConfig = answers.joinConfigs[id+joinMember]
			if r.joins(admission) {
				answer.JoinAddress = admission.Status.JoinAddress
			}
		}
		if reflect.DeepEqual(answer, admission.Status) {
			continue
		}
		admission.Status = answer
		if err := r.client.Status().Update(ctx, admission); err != nil {
			return fmt.Errorf("answer NodeAdmission %s/%s: %w", admission.Namespace, admission.Name, err)
		}
	}
	return nil
}

// redemption says where the code's redemption and the machine's join stand,
// with the node's document as compute answered it (computed) until it has joined.
func (p *networkPass) redemption(
	id string, admission *stationv1alpha1.NodeAdmission, computed stationv1alpha1.NodeAdmissionStatus, now time.Time,
) stationv1alpha1.NodeAdmissionStatus {
	enrolled := p.members.enrolled[id]
	rejoins := rejoinedNodeUID(admission, p.members.enrollmentOf[id], enrolled)
	rejoining, configured := rejoins != "", computed.Config != ""
	phase := redemptionPhase(admission, enrolled, rejoining, configured, now)
	answer := stationv1alpha1.NodeAdmissionStatus{
		ObservedGeneration: admission.Generation, Address: admission.Status.Address,
		Phase: phase, Reason: p.redemptionReason(id, admission, phase, rejoining || configured),
	}
	if admission.Spec.PublicKey != "" {
		answer.RedeemedAt = admission.Spec.RedeemedAt
	}
	if phase == stationv1alpha1.NodeAdmissionJoined {
		return answer
	}
	answer.RejoinsNodeUID = rejoins
	answer.Config, answer.ConfigHash, answer.PublicKey = computed.Config, computed.ConfigHash, computed.PublicKey
	if rejoining && enrolled {
		kept := p.members.answerOf[id]
		answer.Config, answer.ConfigHash, answer.PublicKey = kept.Config, kept.ConfigHash, admission.Spec.PublicKey
	}
	return answer
}

func redemptionPhase(
	admission *stationv1alpha1.NodeAdmission, enrolled, rejoining, configured bool, now time.Time,
) stationv1alpha1.NodeAdmissionPhase {
	redeemed := admission.Spec.PublicKey != ""
	switch {
	case rejoining:
		return stationv1alpha1.NodeAdmissionRedeemed
	case redeemed && (enrolled || admission.Status.Phase == stationv1alpha1.NodeAdmissionJoined):
		return stationv1alpha1.NodeAdmissionJoined
	case redeemed || configured:
		return stationv1alpha1.NodeAdmissionRedeemed
	case !now.Before(admission.Spec.ExpiresAt.Time):
		return stationv1alpha1.NodeAdmissionExpired
	}
	return stationv1alpha1.NodeAdmissionPending
}

// redemptionReason says what keeps the machine from being a node; the first that holds is said.
func (p *networkPass) redemptionReason(
	id string, admission *stationv1alpha1.NodeAdmission, phase stationv1alpha1.NodeAdmissionPhase, configurable bool,
) string {
	site := p.siteOf(admission.Spec.ClusterID, admission.Name)
	switch {
	case p.nodes.noAddress[id] != nil:
		return "no tunnel address: " + p.nodes.noAddress[id].Error()
	case phase == stationv1alpha1.NodeAdmissionJoined:
		return ""
	case site != "" && !p.sites.siteDeclared[site]:
		// A machine admitted into a site nothing declares never gets as far
		// as an enrollment that could be rejected: its admission says it.
		return "the node names the site " + site + ", which the SiteNetwork does not have"
	case phase != stationv1alpha1.NodeAdmissionRedeemed:
		return ""
	case !configurable:
		return "the node is not configurable in the current SiteNetwork"
	}
	return joinStep(admission, p.members.enrollmentOf[id])
}

// rejoinedNodeUID is the Node UID of a machine that joins again as the node it
// already is, with the key it is enrolled with: its cluster has a new control
// plane. It is seen once, when the redemption is first answered, and holds
// until the node has enrolled under another UID. Until then the admission
// answers with the configuration the machine has and keeps it among its peers.
func rejoinedNodeUID(admission *stationv1alpha1.NodeAdmission, enrollment *stationv1alpha1.NetworkEnrollment, enrolled bool) string {
	key := admission.Spec.PublicKey
	if key == "" {
		return ""
	}
	sameKey := enrollment != nil && enrollment.Spec.PublicKey == key
	if !admission.Spec.RedeemedAt.Equal(admission.Status.RedeemedAt) { // not answered yet
		if sameKey {
			return enrollment.Spec.NodeUID
		}
		return ""
	}
	rejoins := admission.Status.RejoinsNodeUID
	if enrolled && sameKey && enrollment.Spec.NodeUID != rejoins {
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
		return r.now().Before(admission.Spec.ExpiresAt.Time)
	}
	// A status of an earlier redemption says nothing of this one.
	answered := admission.Spec.RedeemedAt.Equal(admission.Status.RedeemedAt)
	return !answered || admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined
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
