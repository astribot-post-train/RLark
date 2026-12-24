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

// networkAnswers is what compute says beside the enrollments' own answers: the
// SiteNetwork's status with its Ready and FullyConnected conditions, and the
// documents of the members an admission declares.
type networkAnswers struct {
	status      stationv1alpha1.SiteNetworkStatus
	conditions  []metav1.Condition
	admitted    map[string]stationv1alpha1.NodeAdmissionStatus
	joinConfigs map[string]string
}

// compute computes the network and completes the answer of every enrollment.
func (p *networkPass) compute(topology network.Topology, previous stationv1alpha1.SiteNetworkStatus, now time.Time) networkAnswers {
	answers := networkAnswers{
		status: *previous.DeepCopy(), admitted: map[string]stationv1alpha1.NodeAdmissionStatus{}, joinConfigs: map[string]string{},
	}
	answers.status.Members, answers.status.Unreachable, answers.status.Declared = 0, nil, nil
	result, err := network.Compute(topology, p.members.list)
	if err != nil {
		p.keepLastAnswers(err)
		answers.conditions = []metav1.Condition{
			{Type: "Ready", Status: metav1.ConditionFalse, Reason: "InvalidTopology", Message: err.Error()},
			{Type: "FullyConnected", Status: metav1.ConditionUnknown, Reason: "InvalidTopology",
				Message: "no paths are computed for an invalid SiteNetwork"},
		}
		return answers
	}
	p.answerMembers(result, &answers, now)
	unreachable := p.unreachablePairs(result)
	if len(unreachable) > 0 {
		answers.status.Unreachable = unreachable[:min(32, len(unreachable))]
	}
	answers.conditions = []metav1.Condition{p.readyCondition(), connectedCondition(len(unreachable))}
	return answers
}

// unreachablePairs leaves out the tunnels codes are redeemed through: one is to reach Station API, not every member.
func (p *networkPass) unreachablePairs(result network.Result) []string {
	return slices.DeleteFunc(result.Unreachable, func(pair string) bool {
		from, to, _ := strings.Cut(pair, " -> ")
		return p.members.joining[from] != nil || p.members.joining[to] != nil
	})
}

func (p *networkPass) readyCondition() metav1.Condition {
	if taken := p.members.addressTaken; len(taken) > 0 {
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
	for _, member := range p.members.list {
		if p.members.declaredOnly[member.ID] {
			continue
		}
		answer, last := p.members.answerOf[member.ID], p.members.enrollmentOf[member.ID].Status
		answer.Phase, answer.Reason = stationv1alpha1.NetworkEnrollmentPending, "the SiteNetwork is invalid: "+invalid.Error()
		// An enrolled node keeps the document it has until the declaration is valid again: it may have to fetch it.
		if last.Phase == stationv1alpha1.NetworkEnrollmentEnrolled {
			answer.Phase, answer.PublicKey, answer.Config, answer.ConfigHash = last.Phase, last.PublicKey, last.Config, last.ConfigHash
			answer.Address, answer.TunnelAddress = last.Address, last.TunnelAddress
		}
	}
}

// answerMembers gives every member its computed document.
func (p *networkPass) answerMembers(result network.Result, answers *networkAnswers, now time.Time) {
	memberOfKey := map[string]string{}
	for _, member := range p.members.list {
		memberOfKey[member.PublicKey] = member.ID
	}
	for _, member := range p.members.list {
		config, configured := result.Configs[member.ID]
		if p.members.declaredOnly[member.ID] {
			if configured {
				p.answerDeclared(member, config, answers)
			}
			continue
		}
		answer := p.members.answerOf[member.ID]
		answer.Problems, answer.Relay = result.Problems[member.ID], result.Relays[member.ID]
		if !configured {
			answer.Reason = "the node is not configurable: " + fmt.Sprint(answer.Problems)
			continue
		}
		p.answerEnrolled(member, config, memberOfKey, now)
		answers.status.Members++
	}
}

// answerDeclared gives a member declared ahead of its enrollment its document:
// in the SiteNetwork's status, or for its admission's.
func (p *networkPass) answerDeclared(member network.Member, config network.NodeConfig, answers *networkAnswers) {
	data, hash := document(config)
	if p.members.joining[member.ID] != nil {
		answers.joinConfigs[member.ID] = data
		return
	}
	answers.status.Members++
	if p.members.keyDeclared[member.ID] {
		node := p.nodes.declared[member.ID]
		answers.status.Declared = append(answers.status.Declared, stationv1alpha1.SiteNetworkDeclaredConfig{
			ClusterID: node.ClusterID, NodeName: node.NodeName, Config: data, ConfigHash: hash,
		})
	}
	if p.nodes.admissions[member.ID] != nil {
		answers.admitted[member.ID] = stationv1alpha1.NodeAdmissionStatus{Config: data, ConfigHash: hash, PublicKey: member.PublicKey}
	}
}

// answerEnrolled gives a member its document in its enrollment's answer; a
// leaf's also says what its hubs see of it.
func (p *networkPass) answerEnrolled(member network.Member, config network.NodeConfig, memberOfKey map[string]string, now time.Time) {
	answer := p.members.answerOf[member.ID]
	answer.Phase, answer.Reason = stationv1alpha1.NetworkEnrollmentEnrolled, ""
	// Until the node reports the declared key it is off the tunnel: either
	// it is being rekeyed or the declaration is stale; say so either way.
	if answer.PublicKey != p.members.enrollmentOf[member.ID].Spec.PublicKey {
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
