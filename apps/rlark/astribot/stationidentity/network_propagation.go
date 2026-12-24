package stationidentity

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
)

// How long a new node's key takes to reach its peers (astribot/station: station-controller recomputes every
// peer's document as soon as the SiteNetwork or an admission changes; an enrolled peer's station-agent asks for
// its document every 30 s, with a request timeout of 10 s; a peer's station-gateway applies the document it has
// every 10 s). Twice each, so that one missed round is not a failure.
const (
	PropagationKeyWindow = 2*(30+10)*time.Second + 2*10*time.Second
	// PropagationReportAge is the age of a peer's report beyond which it says nothing of now (station-controller's
	// linkReportAge).
	PropagationReportAge = 2 * time.Minute
	// PropagationLongest is how long a wait goes on that only peers without a fresh report hold up.
	PropagationLongest = 15 * time.Minute
)

// PeerPropagation is what one peer a new node dials reports of the node: whether the peer's tunnel holds the node's
// key (its observation names the node, which it does only for a key in its kernel), and its last handshake with it.
type PeerPropagation struct {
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

// Propagation reads, for each peer the document of self ("<cluster>/<node>") dials, what the peer's latest
// observation says of self, and the longest keepalive of those peers.
func Propagation(ctx context.Context, client dynamic.Interface, enrolled *KeyIndex, self, document string) ([]PeerPropagation, time.Duration, error) {
	var config tunneldoc.NodeConfig
	if err := json.Unmarshal([]byte(document), &config); err != nil {
		return nil, 0, fmt.Errorf("the node's document: %w", err)
	}
	var keys []string
	peers, keepalive := []PeerPropagation{}, time.Duration(0)
	for _, peer := range config.Peers {
		if peer.Endpoint != "" {
			keys = append(keys, peer.PublicKey)
			peers = append(peers, PeerPropagation{Name: "key " + peer.PublicKey[:min(8, len(peer.PublicKey))], PublicKey: peer.PublicKey, Endpoint: peer.Endpoint})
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
		peer.Name = memberName(member)
		// The index is up to 30 s old; the peer's report is read now.
		current, err := client.Resource(NetworkEnrollmentGVR).Namespace(member.GetNamespace()).Get(ctx, member.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, 0, fmt.Errorf("read the observation of %s: %w", peer.Name, err)
		}
		if observation := typed[v1alpha1.NetworkEnrollment](current.Object).Status.Observation; observation != nil {
			peer.observe(observation, self)
		}
	}
	return peers, keepalive, nil
}

// observe takes from the peer's latest report what it says of self.
func (p *PeerPropagation) observe(observation *v1alpha1.NodeObservation, self string) {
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

// PropagationState is what a wait remembers between rounds: when it started (the node's key was declared or
// redeemed) and when each peer was first seen holding the key.
type PropagationState struct {
	Since time.Time            `json:"since"`
	Keyed map[string]time.Time `json:"keyed,omitempty"`
}

// propagationRound is one round of the peers' reports: the peers the node dials, by what is known of each.
type propagationRound struct {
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
func (s *PropagationState) round(peers []PeerPropagation, handshakes map[string]time.Time, now time.Time) propagationRound {
	round := propagationRound{lastKeyed: s.Since}
	for _, peer := range peers {
		round.endpoints = append(round.endpoints, peer.Endpoint)
		reported := peer.ObservedAt != nil && now.Sub(*peer.ObservedAt) <= PropagationReportAge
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
func (r propagationRound) message() string {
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

// JudgePropagation takes one round of the peers' reports and the node's own handshakes (by the peer's key) into the
// state, and says where the wait stands. An error is a wait that the evidence says will not end:
//   - a peer whose fresh report still lacks the key after PropagationKeyWindow;
//   - peers that all hold it and do not shake hands for two keepalives and 15 s: UDP to endpoint, where they dial the
//     node, does not reach it, or, with no endpoint, the peers' endpoints do not answer the node, which alone dials;
//   - only peers without a fresh report, for PropagationLongest.
func JudgePropagation(state *PropagationState, peers []PeerPropagation, handshakes map[string]time.Time, keepalive time.Duration, endpoint string, now time.Time) (string, error) {
	if state.Keyed == nil {
		state.Keyed = map[string]time.Time{}
	}
	if keepalive == 0 {
		keepalive = 25 * time.Second
	}
	round := state.round(peers, handshakes, now)
	message, waited := round.message(), now.Sub(state.Since)
	allKeyed := len(round.keyed) > 0 && len(round.missing) == 0
	noneReported := len(round.keyed) == 0 && len(round.missing) == 0
	switch {
	case len(round.missing) > 0 && waited > PropagationKeyWindow:
		return message, fmt.Errorf(msgKeyNotTaken, strings.Join(round.missing, ", "), PropagationKeyWindow, message)
	case len(round.shaken) > 0:
		return message, nil
	case allKeyed && now.Sub(round.lastKeyed) > 2*keepalive+15*time.Second:
		if endpoint == "" {
			return message, fmt.Errorf(msgNoPeerAnswered, strings.Join(round.endpoints, ", "), message)
		}
		return message, fmt.Errorf(msgNoHandshake, endpoint, message)
	case noneReported && waited > PropagationLongest:
		return message, fmt.Errorf(msgNoPeerReported, PropagationLongest, message)
	}
	return message, nil
}

type propagationRequest struct {
	documentRequest
	State PropagationState `json:"state"`
	// Handshakes are the node's own last handshakes, by the peer's key.
	Handshakes map[string]time.Time `json:"handshakes,omitempty"`
}

// ServePropagation answers a node that waits for its peers to take its key (station-gateway --await-peers), for its
// own identity: its peers' reports of it and the verdict of JudgePropagation, with the state it sends back next time.
func (d *NetworkDocuments) ServePropagation(w http.ResponseWriter, r *http.Request) {
	var request propagationRequest
	if !decodeBody(w, r, &request) || !d.proven(w, request.documentRequest) {
		return
	}
	holder, err := d.holder(r.Context(), request.PublicKey)
	if err != nil {
		unavailable(w, "network propagation", err, "network document storage unavailable")
		return
	}
	if holder == nil {
		writeError(w, http.StatusNotFound, "no document for this key")
		return
	}
	peers, keepalive, err := Propagation(r.Context(), d.Client, d.Enrolled, memberName(holder), nestedString(holder, "status", "config"))
	if err != nil {
		unavailable(w, "network propagation", err, "the peers' observations are unavailable")
		return
	}
	now := clock(d.Now)
	if request.State.Since.IsZero() || request.State.Since.After(now) {
		request.State.Since = now
	}
	message, verdict := JudgePropagation(&request.State, peers, request.Handshakes, keepalive, "", now)
	answer := map[string]any{"peers": peers, "state": request.State, "message": message}
	if verdict != nil {
		answer["failure"] = verdict.Error()
	}
	writeJSON(w, http.StatusOK, answer)
}
