package controller

import (
	"cmp"
	"slices"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// links says what the Hubs a Leaf dials, the peers its configuration gives an
// endpoint, see of it: each one's latest report.
func (p *networkPass) links(
	leaf string, config network.NodeConfig, memberOfKey map[string]string, now time.Time,
) []stationv1alpha1.NetworkEnrollmentLink {
	var links []stationv1alpha1.NetworkEnrollmentLink
	for _, peer := range config.Peers {
		if peer.Endpoint == "" {
			continue
		}
		hub := memberOfKey[peer.PublicKey]
		var previous stationv1alpha1.NetworkEnrollmentLink
		for _, stored := range p.node(leaf).enrollment.Status.Links {
			if stored.Hub == hub {
				previous = stored
			}
		}
		links = append(links, linkState(hub, leaf, p.node(hub).enrollment, previous, now))
	}
	return links
}

// linkSummary names hubs and, at most, the time the last one went silent, so
// it changes only when a link changes state.
func linkSummary(links []stationv1alpha1.NetworkEnrollmentLink) string {
	hubs := map[stationv1alpha1.NetworkLinkState][]string{}
	var silentSince time.Time
	for _, link := range links {
		hubs[link.State] = append(hubs[link.State], link.Hub)
		if link.State == stationv1alpha1.NetworkLinkSilent && link.Since.After(silentSince) {
			silentSince = link.Since.Time
		}
	}
	var lines []string
	if unanswered := hubs[stationv1alpha1.NetworkLinkUnanswered]; len(unanswered) > 0 {
		lines = append(lines, "this node's requests arrive at "+strings.Join(unanswered, ", ")+
			" and no session forms: the answers do not get back to it")
	}
	if silent := hubs[stationv1alpha1.NetworkLinkSilent]; len(silent) > 0 && len(silent) == len(links) {
		lines = append(lines, "nothing arrives from this node at any hub it dials since "+silentSince.UTC().Format(time.RFC3339))
	} else if len(silent) > 0 {
		lines = append(lines, "nothing arrives from this node at "+strings.Join(silent, ", "))
	}
	if unknown := hubs[stationv1alpha1.NetworkLinkUnknown]; len(unknown) > 0 {
		lines = append(lines, "no current report of this node from "+strings.Join(unknown, ", "))
	}
	return strings.Join(lines, "; ")
}

// linkState is what a Hub's latest report says of its link with a Leaf,
// against what was stored of it before.
func linkState(
	hub, leaf string, hubEnrollment *stationv1alpha1.NetworkEnrollment, previous stationv1alpha1.NetworkEnrollmentLink, now time.Time,
) stationv1alpha1.NetworkEnrollmentLink {
	link := stationv1alpha1.NetworkEnrollmentLink{Hub: hub, State: stationv1alpha1.NetworkLinkUnknown}
	if seen, reported := currentReport(hubEnrollment, leaf, now); seen != nil {
		link = seenLink(link, seen, reported, previous, now)
	}
	link.Since = previous.Since
	if link.State != previous.State {
		link.Since = metav1.NewTime(now)
	}
	return link
}

// currentReport is what a Hub says of a Leaf in a report recent enough to go by, nil when it says nothing.
func currentReport(
	hub *stationv1alpha1.NetworkEnrollment, leaf string, now time.Time,
) (*stationv1alpha1.WireguardPeerObservation, metav1.Time) {
	if hub == nil || hub.Status.Observation == nil || hub.Status.Observation.Wireguard == nil {
		return nil, metav1.Time{}
	}
	observation := hub.Status.Observation
	i := slices.IndexFunc(observation.Wireguard.Peers, func(peer stationv1alpha1.WireguardPeerObservation) bool { return peer.Name == leaf })
	if i < 0 || now.Sub(observation.ReportedAt.Time) >= stationv1alpha1.ObservationFresh {
		return nil, metav1.Time{}
	}
	// What is kept of a report's time is kept to the second, as the API server stores it.
	return &observation.Wireguard.Peers[i], observation.ReportedAt.Rfc3339Copy()
}

// seenLink judges a link its Hub reports. The counter a stale handshake is judged by is stored on the link.
func seenLink(
	link stationv1alpha1.NetworkEnrollmentLink, seen *stationv1alpha1.WireguardPeerObservation, reported metav1.Time,
	previous stationv1alpha1.NetworkEnrollmentLink, now time.Time,
) stationv1alpha1.NetworkEnrollmentLink {
	stale := link
	stale.LatestHandshake, stale.ReceivedBytes, stale.ObservedAt = seen.LatestHandshake, seen.ReceivedBytes, &reported
	switch {
	case seen.LatestHandshake != nil && now.Sub(seen.LatestHandshake.Time) < nodeapi.HandshakeAge:
		link.State = stationv1alpha1.NetworkLinkConnected
		return link
	case previous.ObservedAt == nil || seen.ReceivedBytes < previous.ReceivedBytes:
		// The first report with a stale handshake, or with a counter the hub
		// started again, only gives the counter to compare the next one with:
		// until then the link keeps the state it had.
		stale.State = cmp.Or(previous.State, stationv1alpha1.NetworkLinkUnknown)
		return stale
	case !reported.After(previous.ObservedAt.Time):
		return previous
	case seen.ReceivedBytes > previous.ReceivedBytes:
		stale.State = stationv1alpha1.NetworkLinkUnanswered
		return stale
	case previous.State == stationv1alpha1.NetworkLinkSilent:
		// Nothing moved: the stored counter still serves, and the status is
		// not written again for a newer report time.
		return previous
	}
	stale.State = stationv1alpha1.NetworkLinkSilent
	return stale
}
