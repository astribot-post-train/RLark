package controller

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// compute computes the network and completes the answer of every node. It
// brings the SiteNetwork's status to it, and answers its Ready and FullyConnected conditions.
func (p *networkPass) compute(topology network.Topology, status *stationv1alpha1.SiteNetworkStatus, now time.Time) []metav1.Condition {
	status.Members, status.Unreachable, status.Declared = 0, nil, nil
	result, err := network.Compute(topology, p.members)
	if err != nil {
		p.keepLastAnswers(err)
		return []metav1.Condition{
			{Type: "Ready", Status: metav1.ConditionFalse, Reason: "InvalidTopology", Message: err.Error()},
			{Type: "FullyConnected", Status: metav1.ConditionUnknown, Reason: "InvalidTopology",
				Message: "no paths are computed for an invalid SiteNetwork"},
		}
	}
	p.answerMembers(result, status, now)
	unreachable := p.unreachablePairs(result)
	for _, pair := range unreachable[:min(32, len(unreachable))] { // the field's limit
		status.Unreachable = append(status.Unreachable, pair.From+" -> "+pair.To)
	}
	return []metav1.Condition{p.readyCondition(), connectedCondition(len(unreachable))}
}

// unreachablePairs leaves out the tunnels codes are redeemed through: one is to reach Station API, not every member.
func (p *networkPass) unreachablePairs(result network.Result) []network.Pair {
	return slices.DeleteFunc(result.Unreachable, func(pair network.Pair) bool {
		return p.joinTunnels[pair.From] != nil || p.joinTunnels[pair.To] != nil
	})
}

func (p *networkPass) readyCondition() metav1.Condition {
	if taken := p.addressTaken; len(taken) > 0 {
		return metav1.Condition{Type: "Ready", Status: metav1.ConditionFalse, Reason: "AddressTaken",
			Message: strings.Join(taken, "; ") + ": left out"}
	}
	return metav1.Condition{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Computed",
		Message: "every enrollment is answered from the current topology"}
}

func connectedCondition(unreachable int) metav1.Condition {
	if unreachable > 0 {
		return metav1.Condition{Type: "FullyConnected", Status: metav1.ConditionFalse, Reason: "UnreachablePairs",
			Message: strconv.Itoa(unreachable) + " ordered pairs of members have no path"}
	}
	return metav1.Condition{Type: "FullyConnected", Status: metav1.ConditionTrue, Reason: "AllPairsReachable",
		Message: "every pair of members has a path"}
}

// keepLastAnswers answers the enrollments under a SiteNetwork that is invalid.
func (p *networkPass) keepLastAnswers(invalid error) {
	for _, node := range p.nodes {
		if node.membership != enrolledMember {
			continue
		}
		answer, last := node.answer, node.enrollment.Status
		answer.Phase, answer.Reason = stationv1alpha1.NetworkEnrollmentPending, "the SiteNetwork is invalid: "+invalid.Error()
		// An enrolled node keeps the document it has until the declaration is valid again: it may have to fetch it.
		if last.Phase == stationv1alpha1.NetworkEnrollmentEnrolled {
			answer.Phase, answer.PublicKey, answer.Config, answer.ConfigHash = last.Phase, last.PublicKey, last.Config, last.ConfigHash
			answer.Address, answer.TunnelAddress = last.Address, last.TunnelAddress
		}
	}
}

// answerMembers gives every member its computed document.
func (p *networkPass) answerMembers(result network.Result, status *stationv1alpha1.SiteNetworkStatus, now time.Time) {
	memberOfKey := map[string]string{}
	for _, member := range p.members {
		memberOfKey[member.PublicKey] = member.ID
	}
	for _, member := range p.members {
		config, configured := result.Configs[member.ID]
		node := p.node(member.ID)
		if node.membership != enrolledMember {
			if configured {
				p.answerDeclared(member, config, status)
			}
			continue
		}
		answer := node.answer
		answer.Problems, answer.Relay = result.Problems[member.ID], result.Relays[member.ID]
		if !configured {
			answer.Reason = "the node is not configurable: " + fmt.Sprint(answer.Problems)
			continue
		}
		p.answerEnrolled(member, config, memberOfKey, now)
		status.Members++
	}
}

// answerDeclared gives a member declared ahead of its enrollment its document:
// in the SiteNetwork's status, or for its admission's.
func (p *networkPass) answerDeclared(member network.Member, config network.NodeConfig, status *stationv1alpha1.SiteNetworkStatus) {
	data, hash := document(config)
	if joining := p.joinTunnels[member.ID]; joining != nil {
		joining.joinConfig = data
		return
	}
	status.Members++
	node := p.node(member.ID)
	if node.membership == declaredMember {
		status.Declared = append(status.Declared, stationv1alpha1.SiteNetworkDeclaredConfig{
			ClusterID: node.declared.ClusterID, NodeName: node.declared.NodeName, Config: data, ConfigHash: hash,
		})
	}
	node.computed = stationv1alpha1.NodeAdmissionStatus{Config: data, ConfigHash: hash, PublicKey: member.PublicKey}
}

// answerEnrolled gives a member its document in its enrollment's answer; a
// leaf's also says what its hubs see of it.
func (p *networkPass) answerEnrolled(member network.Member, config network.NodeConfig, memberOfKey map[string]string, now time.Time) {
	node := p.node(member.ID)
	answer := node.answer
	answer.Phase, answer.Reason = stationv1alpha1.NetworkEnrollmentEnrolled, ""
	// Until the node reports the declared key it is off the tunnel: either
	// it is being rekeyed or the declaration is stale; say so either way.
	if answer.PublicKey != node.enrollment.Spec.PublicKey {
		answer.Reason = "the SiteNetwork declares another key: the node is rekeyed and must start with it"
	}
	answer.Config, answer.ConfigHash = document(config)
	answer.TunnelAddress, answer.Address = member.Address, cmp.Or(member.NodeAddress, member.Address)
	if member.Role == network.RoleLeaf {
		answer.Links = p.links(member.ID, config, memberOfKey, now)
		answer.LinkSummary = linkSummary(answer.Links)
	}
}

// document is a node's configuration as it is served, and its SHA-256.
func document(config network.NodeConfig) (string, string) {
	data, _ := json.Marshal(config)
	digest := sha256.Sum256(data)
	return string(data), hex.EncodeToString(digest[:])
}
