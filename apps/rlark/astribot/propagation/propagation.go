// Package propagation follows how far a new node's key has come to the peers it dials, from what those peers report, and
// judges whether the wait for them can still end. Station API and the join workflow both wait so.
package propagation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/keyindex"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
)

// Longest is how long a wait goes on that only peers without a fresh report hold up.
const Longest = 15 * time.Minute

// Peer is what one peer a new node dials reports of the node: whether the peer's tunnel holds the node's
// key (its observation names the node, which it does only for a key in its kernel), and its last handshake with it.
type Peer struct {
	// Name is the peer as "<cluster>/<node>", or its key's beginning when no member holds the key.
	Name, PublicKey string
	// Endpoint is where the node dials the peer.
	Endpoint string
	// ObservedAt is when the peer last reported; nil, never.
	ObservedAt *time.Time
	HasKey     bool
	Handshake  *time.Time
}

// Evidence is what one round of a wait has to go by.
type Evidence struct {
	// Peers are those the node dials, Keepalive the longest keepalive of them.
	Peers     []Peer
	Keepalive time.Duration
	// Handshakes are the node's own last handshakes, by the peer's key.
	Handshakes map[string]time.Time
	At         time.Time
}

// ReadPeers fills in, for each peer the document of self ("<cluster>/<node>") dials, what the peer's latest
// observation says of self.
func (e *Evidence) ReadPeers(
	ctx context.Context, client dynamic.Interface, enrolled *keyindex.Index, self, document string,
) error {
	var config tunneldoc.NodeConfig
	if err := json.Unmarshal([]byte(document), &config); err != nil {
		return fmt.Errorf("the node's document: %w", err)
	}
	var keys []string
	for _, peer := range config.Peers {
		if peer.Endpoint != "" {
			keys = append(keys, peer.PublicKey)
			unnamed := "key " + peer.PublicKey[:min(8, len(peer.PublicKey))]
			e.Peers = append(e.Peers, Peer{Name: unnamed, PublicKey: peer.PublicKey, Endpoint: peer.Endpoint})
			e.Keepalive = max(e.Keepalive, time.Duration(peer.KeepaliveSeconds)*time.Second)
		}
	}
	members, err := enrolled.Lookup(ctx, keys...)
	if err != nil {
		return fmt.Errorf("list NetworkEnrollments: %w", err)
	}
	for i := range e.Peers {
		peer := &e.Peers[i]
		member := members[peer.PublicKey]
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
			return fmt.Errorf("read the observation of %s: %w", peer.Name, err)
		}
		if observation := current.Status.Observation; observation != nil {
			peer.observe(observation, self)
		}
	}
	return nil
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
func (s *State) round(seen Evidence) peerRound {
	if s.Keyed == nil {
		s.Keyed = map[string]time.Time{}
	}
	round := peerRound{lastKeyed: s.Since}
	for _, peer := range seen.Peers {
		round.endpoints = append(round.endpoints, peer.Endpoint)
		reported := peer.ObservedAt != nil && seen.At.Sub(*peer.ObservedAt) <= v1alpha1.ObservationFresh
		// The node's own handshake counts always; a peer's report of one only when the report is fresh and the
		// handshake is not older than the wait (an earlier machine of the same name).
		handshake, shaken := seen.Handshakes[peer.PublicKey]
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
			if _, known := s.Keyed[peer.Name]; !known {
				s.Keyed[peer.Name] = seen.At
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

// Verdict is where a wait stands after a round, as the console shows it. Failure is why it will not end by the evidence,
// "" while it may.
type Verdict struct{ Message, Failure string }

// Judge takes one round into the state and says where the wait stands. It fails on
//   - a peer whose fresh report still lacks the key after nodeapi.KeyWindow;
//   - peers that all hold it and do not shake hands for two keepalives and 15 s: UDP to endpoint, where they dial the
//     node, does not reach it, or, with no endpoint, the peers' endpoints do not answer the node, which alone dials;
//   - only peers without a fresh report, for Longest.
func (s *State) Judge(seen Evidence, endpoint string) Verdict {
	round := s.round(seen)
	message, waited := round.message(), seen.At.Sub(s.Since)
	allKeyed := len(round.keyed) > 0 && len(round.missing) == 0
	noneReported := len(round.keyed) == 0 && len(round.missing) == 0
	failure := ""
	switch {
	case len(round.missing) > 0 && waited > nodeapi.KeyWindow:
		failure = fmt.Sprintf(msgKeyNotTaken, strings.Join(round.missing, ", "), nodeapi.KeyWindow, message)
	case len(round.shaken) > 0:
	case allKeyed && seen.At.Sub(round.lastKeyed) > 2*seen.Keepalive+15*time.Second:
		failure = fmt.Sprintf(msgNoHandshake, endpoint, message)
		if endpoint == "" {
			failure = fmt.Sprintf(msgNoPeerAnswered, strings.Join(round.endpoints, ", "), message)
		}
	case noneReported && waited > Longest:
		failure = fmt.Sprintf(msgNoPeerReported, Longest, message)
	}
	return Verdict{Message: message, Failure: failure}
}
