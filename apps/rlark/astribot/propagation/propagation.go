// Package propagation follows how far a new node's key has come to the peers it dials, from what those peers report, and
// judges whether the wait for them can still end. Station API and the join workflow both wait so.
package propagation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
)

const (
	// reportAge is the age of a peer's report beyond which it says nothing of now (station-controller's
	// linkReportAge).
	reportAge = 2 * time.Minute
	// Longest is how long a wait goes on that only peers without a fresh report hold up.
	Longest = 15 * time.Minute
)

// Peer is what one peer a new node dials reports of the node: whether the peer's tunnel holds the node's
// key (its observation names the node, which it does only for a key in its kernel), and its last handshake with it.
type Peer struct {
	// Name is the peer as "<cluster>/<node>", or its key's beginning when no member holds the key.
	Name      string `json:"name"`
	PublicKey string `json:"publicKey"`
	// Endpoint is where the node dials the peer.
	Endpoint string `json:"endpoint"`
	// ObservedAt is when the peer last reported; nil, never.
	ObservedAt *time.Time `json:"observedAt,omitempty"`
	HasKey     bool       `json:"hasKey"`
	Handshake  *time.Time `json:"handshake,omitempty"`
}

// Read reads, for each peer the document of self ("<cluster>/<node>") dials, what the peer's latest
// observation says of self, and the longest keepalive of those peers.
func Read(
	ctx context.Context, client dynamic.Interface, enrolled *stationidentity.KeyIndex, self, document string,
) ([]Peer, time.Duration, error) {
	var config tunneldoc.NodeConfig
	if err := json.Unmarshal([]byte(document), &config); err != nil {
		return nil, 0, fmt.Errorf("the node's document: %w", err)
	}
	var keys []string
	peers, keepalive := []Peer{}, time.Duration(0)
	for _, peer := range config.Peers {
		if peer.Endpoint != "" {
			keys = append(keys, peer.PublicKey)
			unnamed := "key " + peer.PublicKey[:min(8, len(peer.PublicKey))]
			peers = append(peers, Peer{Name: unnamed, PublicKey: peer.PublicKey, Endpoint: peer.Endpoint})
			keepalive = max(keepalive, time.Duration(peer.KeepaliveSeconds)*time.Second)
		}
	}
	members, err := enrolled.Lookup(ctx, keys...)
	if err != nil {
		return nil, 0, fmt.Errorf("list NetworkEnrollments: %w", err)
	}
	for i := range peers {
		peer, member := &peers[i], members[peers[i].PublicKey]
		if member == nil {
			continue
		}
		peer.Name = member.Member()
		// The index is up to 30 s old; the peer's report is read now.
		enrollments := client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(member.Namespace)
		current, err := typedobject.Get[v1alpha1.NetworkEnrollment](ctx, enrollments, member.Name)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, 0, fmt.Errorf("read the observation of %s: %w", peer.Name, err)
		}
		if observation := current.Status.Observation; observation != nil {
			peer.observe(observation, self)
		}
	}
	return peers, keepalive, nil
}

// observe takes from the peer's latest report what it says of self.
func (p *Peer) observe(observation *v1alpha1.NodeObservation, self string) {
	p.ObservedAt = &observation.ReportedAt.Time
	if observation.Wireguard == nil {
		return
	}
	for _, entry := range observation.Wireguard.Peers {
		if entry.Name != self {
			continue
		}
		p.HasKey = true
		if entry.LatestHandshake != nil {
			p.Handshake = &entry.LatestHandshake.Time
		}
	}
}

// State is what a wait remembers between rounds: when it started (the node's key was declared or
// redeemed) and when each peer was first seen holding the key.
type State struct {
	Since time.Time            `json:"since"`
	Keyed map[string]time.Time `json:"keyed,omitempty"`
}

// peerRound is one round of the peers' reports: the peers the node dials, by what is known of each.
type peerRound struct {
	// endpoints are where the node dials the peers.
	endpoints []string
	// Of the peers with a fresh report, keyed hold the node's key and missing do not; silent have no fresh report.
	keyed, missing, silent []string
	// shaken are the peers a handshake is known with, each with its time.
	shaken []string
	// lastKeyed is when the last of keyed was first seen with the key, or the wait's start.
	lastKeyed time.Time
}

// round sorts the peers by their reports and the node's own handshakes, and remembers when each first had the key.
func (s *State) round(peers []Peer, handshakes map[string]time.Time, now time.Time) peerRound {
	round := peerRound{lastKeyed: s.Since}
	for _, peer := range peers {
		round.endpoints = append(round.endpoints, peer.Endpoint)
		reported := peer.ObservedAt != nil && now.Sub(*peer.ObservedAt) <= reportAge
		// The node's own handshake counts always; a peer's report of one only when the report is fresh and the
		// handshake is not older than the wait (an earlier machine of the same name).
		handshake, shaken := handshakes[peer.PublicKey]
		if !shaken && reported && peer.Handshake != nil && !peer.Handshake.Before(s.Since) {
			handshake = *peer.Handshake
		}
		if !handshake.IsZero() {
			round.shaken = append(round.shaken, peer.Name+" "+handshake.Local().Format("15:04:05"))
		}
		switch {
		case !reported:
			round.silent = append(round.silent, peer.Name)
		case !peer.HasKey:
			round.missing = append(round.missing, peer.Name)
		default:
			round.keyed = append(round.keyed, peer.Name)
			if _, seen := s.Keyed[peer.Name]; !seen {
				s.Keyed[peer.Name] = now
			}
			if at := s.Keyed[peer.Name]; at.After(round.lastKeyed) {
				round.lastKeyed = at
			}
		}
	}
	return round
}

// message is where the round stands, as the console shows it.
func (r peerRound) message() string {
	message := fmt.Sprintf(msgPeersKeyed, len(r.keyed), len(r.keyed)+len(r.missing))
	if len(r.missing) > 0 {
		message += fmt.Sprintf(msgPeersWaiting, strings.Join(r.missing, ", "))
	}
	if len(r.shaken) > 0 {
		message += fmt.Sprintf(msgPeersShaken, strings.Join(r.shaken, ", "))
	} else {
		message += msgPeersNotShaken
	}
	if len(r.silent) > 0 {
		message += fmt.Sprintf(msgPeersSilent, strings.Join(r.silent, ", "))
	}
	return message
}

// Judge takes one round of the peers' reports and the node's own handshakes (by the peer's key) into the
// state, and says where the wait stands. An error is a wait that the evidence says will not end:
//   - a peer whose fresh report still lacks the key after nodeapi.KeyWindow;
//   - peers that all hold it and do not shake hands for two keepalives and 15 s: UDP to endpoint, where they dial the
//     node, does not reach it, or, with no endpoint, the peers' endpoints do not answer the node, which alone dials;
//   - only peers without a fresh report, for Longest.
func Judge(
	state *State, peers []Peer, handshakes map[string]time.Time,
	keepalive time.Duration, endpoint string, now time.Time,
) (string, error) {
	if state.Keyed == nil {
		state.Keyed = map[string]time.Time{}
	}
	round := state.round(peers, handshakes, now)
	message, waited := round.message(), now.Sub(state.Since)
	allKeyed := len(round.keyed) > 0 && len(round.missing) == 0
	noneReported := len(round.keyed) == 0 && len(round.missing) == 0
	switch {
	case len(round.missing) > 0 && waited > nodeapi.KeyWindow:
		return message, fmt.Errorf(msgKeyNotTaken, strings.Join(round.missing, ", "), nodeapi.KeyWindow, message)
	case len(round.shaken) > 0:
		return message, nil
	case allKeyed && now.Sub(round.lastKeyed) > 2*keepalive+15*time.Second:
		if endpoint == "" {
			return message, fmt.Errorf(msgNoPeerAnswered, strings.Join(round.endpoints, ", "), message)
		}
		return message, fmt.Errorf(msgNoHandshake, endpoint, message)
	case noneReported && waited > Longest:
		return message, fmt.Errorf(msgNoPeerReported, Longest, message)
	}
	return message, nil
}
