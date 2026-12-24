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
func (r *NetworkReconciler) allocateAddresses(ctx context.Context, spec stationv1alpha1.SiteNetworkSpec, admissionList []stationv1alpha1.NodeAdmission) (networkNodes, error) {
	nodes := networkNodes{declared: map[string]stationv1alpha1.SiteNetworkNode{}, admissions: map[string]*stationv1alpha1.NodeAdmission{}, holderOf: map[string]string{}, noAddress: map[string]error{}}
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
		id := admission.Spec.ClusterID + "/" + admission.Name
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
		n.declared[node.ClusterID+"/"+node.NodeName] = node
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
			n.holderOf[address] = admission.Spec.ClusterID + "/" + admission.Name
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
	for id, admission := range p.admissions {
		site := p.siteOf(admission.Spec.ClusterID, admission.Name)
		if !p.siteDeclared[site] {
			continue
		}
		if admission.Spec.PublicKey != "" && !p.enrolled[id] && !p.declaredOnly[id] {
			node := p.declared[id]
			p.declaredOnly[id] = true
			p.members = append(p.members, network.Member{ID: id, Site: site, Role: network.RoleLeaf, PublicKey: admission.Spec.PublicKey, Address: admission.Status.Address, ListenPort: int(node.ListenPort), Uplink: node.Uplink})
		}
		if r.joins(admission) && admission.Status.JoinAddress != "" {
			p.joining[id+joinMember], p.declaredOnly[id+joinMember] = admission, true
			p.members = append(p.members, network.Member{ID: id + joinMember, Site: site, Role: network.RoleLeaf, PublicKey: admission.Spec.JoinKey, Address: admission.Status.JoinAddress})
		}
	}
}

// answerAdmissions writes every admission's answer: its address, and where
// its redemption and join stand.
func (r *NetworkReconciler) answerAdmissions(ctx context.Context, p *networkPass) error {
	now := r.now()
	for id, admission := range p.admissions {
		answer := p.admitted[id]
		answer.ObservedGeneration, answer.Address = admission.Generation, admission.Status.Address
		answer.JoinConfig = p.joinConfigs[id+joinMember]
		if r.joins(admission) {
			answer.JoinAddress = admission.Status.JoinAddress
		}
		answer = p.redemption(id, admission, answer, now)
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

// redemption says in an admission's answer where the code's redemption and the machine's join stand.
func (p *networkPass) redemption(id string, admission *stationv1alpha1.NodeAdmission, answer stationv1alpha1.NodeAdmissionStatus, now time.Time) stationv1alpha1.NodeAdmissionStatus {
	key, enrollment, enrolled := admission.Spec.PublicKey, p.enrollmentOf[id], p.enrolled[id]
	if key != "" {
		answer.RedeemedAt = admission.Spec.RedeemedAt
	}
	sameKey := key != "" && enrollment != nil && enrollment.Spec.PublicKey == key
	rejoins := rejoinedNodeUID(admission, enrollment, sameKey)
	enrolledAnew := enrolled && sameKey && enrollment.Spec.NodeUID != rejoins
	switch {
	case rejoins != "" && !enrolledAnew:
		answer.Phase, answer.RejoinsNodeUID = stationv1alpha1.NodeAdmissionRedeemed, rejoins
		if enrolled {
			answer.Config, answer.ConfigHash, answer.PublicKey = p.answers[id].Config, p.answers[id].ConfigHash, key
		}
	case key != "" && (enrolled || admission.Status.Phase == stationv1alpha1.NodeAdmissionJoined):
		answer = stationv1alpha1.NodeAdmissionStatus{ObservedGeneration: answer.ObservedGeneration, Address: answer.Address, Phase: stationv1alpha1.NodeAdmissionJoined, RedeemedAt: answer.RedeemedAt}
	case answer.Config != "":
		answer.Phase = stationv1alpha1.NodeAdmissionRedeemed
	case key != "":
		answer.Phase, answer.Reason = stationv1alpha1.NodeAdmissionRedeemed, "the node is not configurable in the current SiteNetwork"
	case !now.Before(admission.Spec.ExpiresAt.Time):
		answer.Phase = stationv1alpha1.NodeAdmissionExpired
	default:
		answer.Phase = stationv1alpha1.NodeAdmissionPending
	}
	if answer.Phase == stationv1alpha1.NodeAdmissionRedeemed && answer.Reason == "" {
		answer.Reason = joinStep(admission, enrollment)
	}
	// A machine admitted into a site nothing declares never gets as far
	// as an enrollment that could be rejected: its admission says it.
	if site := p.siteOf(admission.Spec.ClusterID, admission.Name); site != "" && !p.siteDeclared[site] && answer.Phase != stationv1alpha1.NodeAdmissionJoined {
		answer.Reason = "the node names the site " + site + ", which the SiteNetwork does not have"
	}
	if err := p.noAddress[id]; err != nil {
		answer.Reason = "no tunnel address: " + err.Error()
	}
	return answer
}

// rejoinedNodeUID: a machine that redeems a code as the node it already is, with the
// key it is enrolled with, joins again: its cluster has a new control
// plane. Its admission answers with the configuration it has until
// the node has enrolled from there, under a new Node UID; until then
// the admission also keeps the node among its peers while its record
// passes to the new Node. Whether it is that case is seen once, when the
// redemption is first answered.
func rejoinedNodeUID(admission *stationv1alpha1.NodeAdmission, enrollment *stationv1alpha1.NetworkEnrollment, sameKey bool) string {
	switch {
	case admission.Spec.PublicKey == "":
		return ""
	case admission.Spec.RedeemedAt.Equal(admission.Status.RedeemedAt):
		return admission.Status.RejoinsNodeUID
	case sameKey:
		return enrollment.Spec.NodeUID
	}
	return ""
}

// joinMember ends the member ID of the tunnel a code is redeemed through.
const joinMember = "/join"

// joins says whether a machine may redeem the admission's code through a tunnel of the code's own (JoinKey): while
// the code is open, and once a machine has redeemed it until that machine is a node.
func (r *NetworkReconciler) joins(admission *stationv1alpha1.NodeAdmission) bool {
	open := admission.Spec.PublicKey != "" || r.now().Before(admission.Spec.ExpiresAt.Time)
	joined := admission.Spec.PublicKey != "" && admission.Status.Phase == stationv1alpha1.NodeAdmissionJoined && admission.Spec.RedeemedAt.Equal(admission.Status.RedeemedAt)
	return admission.Spec.JoinKey != "" && open && !joined
}

// JoinTokenIssuedAnnotation is, on a NodeAdmission, when Station API last gave
// the machine that redeemed it a token to join its cluster with.
const JoinTokenIssuedAnnotation = "station.rlark.io/join-token-issued-at"

// joinStep says where the join of a redeemed admission that has its tunnel
// stands, from what the management plane holds of it: a code the console
// shows in its language, and the details in English.
func joinStep(admission *stationv1alpha1.NodeAdmission, enrollment *stationv1alpha1.NetworkEnrollment) string {
	if admission.Spec.Labels[RobotHolderLabel] == RobotHeldVendor {
		return "" // it has its tunnel, which is all it is to have while its vendor holds it
	}
	token, _ := time.Parse(time.RFC3339, admission.Annotations[JoinTokenIssuedAnnotation])
	if token.IsZero() || admission.Spec.RedeemedAt != nil && token.Before(admission.Spec.RedeemedAt.Time) {
		return "JoinTokenNotFetched: the machine has its tunnel configuration and has not come back for its join token: the installer on it is not running, or cannot reach Station API"
	}
	if enrollment == nil || enrollment.Status.Observation == nil || enrollment.Status.Observation.ReportedAt.Time.Before(token) {
		return "NodeNotReported: a join token was issued at " + token.UTC().Format(time.RFC3339) + " and no node reported under this name: kubeadm join failed, or the node's station-agent did not start (see the install output; an SSH join logs to /var/log/rlark-join.log on the machine)"
	}
	reportedUID, status := enrollment.Status.Observation.NodeUID, &enrollment.Status
	switch {
	case reportedUID != enrollment.Spec.NodeUID:
		step := "NodeRecordOfEarlierNode: the node reported (UID " + reportedUID + "); the station node record is still of the name's earlier Node"
		if status.Node != nil {
			if matched := apimeta.FindStatusCondition(status.Node.Conditions, "IdentityMatched"); matched != nil && matched.Status == metav1.ConditionFalse {
				step += ": " + matched.Message
			}
		}
		return step
	case enrollment.Spec.Retired:
		return "NodeRecordRetired: the node reported, but it was removed and its station node record is retired: a new admission restores the record"
	case status.Phase != stationv1alpha1.NetworkEnrollmentEnrolled && status.Reason != "":
		return "TunnelNotEnrolled: the node reported; its tunnel enrollment has not passed: " + status.Reason
	default:
		return "TunnelEnrolling: the node reported; it is to enroll its tunnel under its own identity"
	}
}
