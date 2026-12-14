package controller

import (
	"cmp"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// links says what the Hubs a Leaf dials, the peers its configuration gives an
// endpoint, see of it: each one's latest report. The summary names hubs and,
// at most, the time the last one went silent, so it changes only when a link
// changes state.
func (p *networkPass) links(leaf string, config network.NodeConfig, memberOfKey map[string]string, now time.Time) ([]stationv1alpha1.NetworkEnrollmentLink, string) {
	var links []stationv1alpha1.NetworkEnrollmentLink
	var unanswered, silent, unknown []string
	var silentSince time.Time
	for _, peer := range config.Peers {
		if peer.Endpoint == "" {
			continue
		}
		hub := memberOfKey[peer.PublicKey]
		var previous stationv1alpha1.NetworkEnrollmentLink
		for _, stored := range p.enrollmentOf[leaf].Status.Links {
			if stored.Hub == hub {
				previous = stored
			}
		}
		link := linkState(hub, leaf, p.enrollmentOf[hub], previous, now)
		switch link.State {
		case stationv1alpha1.NetworkLinkUnanswered:
			unanswered = append(unanswered, link.Hub)
		case stationv1alpha1.NetworkLinkSilent:
			silent = append(silent, link.Hub)
			if link.Since.After(silentSince) {
				silentSince = link.Since.Time
			}
		case stationv1alpha1.NetworkLinkUnknown:
			unknown = append(unknown, link.Hub)
		}
		links = append(links, link)
	}
	var lines []string
	if len(unanswered) > 0 {
		lines = append(lines, "this node's requests arrive at "+strings.Join(unanswered, ", ")+" and no session forms: the answers do not get back to it")
	}
	if len(silent) > 0 && len(silent) == len(links) {
		lines = append(lines, "nothing arrives from this node at any hub it dials since "+silentSince.UTC().Format(time.RFC3339))
	} else if len(silent) > 0 {
		lines = append(lines, "nothing arrives from this node at "+strings.Join(silent, ", "))
	}
	if len(unknown) > 0 {
		lines = append(lines, "no current report of this node from "+strings.Join(unknown, ", "))
	}
	return links, strings.Join(lines, "; ")
}

// linkState is what a Hub's latest report says of its link with a Leaf,
// against what was stored of it before.
func linkState(hub, leaf string, hubEnrollment *stationv1alpha1.NetworkEnrollment, previous stationv1alpha1.NetworkEnrollmentLink, now time.Time) stationv1alpha1.NetworkEnrollmentLink {
	link := stationv1alpha1.NetworkEnrollmentLink{Hub: hub, State: stationv1alpha1.NetworkLinkUnknown}
	// What is kept of a report's time is kept to the second, as the API server stores it.
	var seen *stationv1alpha1.WireguardPeerObservation
	var reported metav1.Time
	if hubEnrollment != nil && hubEnrollment.Status.Observation != nil && hubEnrollment.Status.Observation.Wireguard != nil && now.Sub(hubEnrollment.Status.Observation.ReportedAt.Time) < linkReportAge {
		observation := hubEnrollment.Status.Observation
		reported = observation.ReportedAt.Rfc3339Copy()
		for i := range observation.Wireguard.Peers {
			if observation.Wireguard.Peers[i].Name == leaf {
				seen = &observation.Wireguard.Peers[i]
			}
		}
	}
	stale := link
	if seen != nil {
		stale.LatestHandshake, stale.ReceivedBytes, stale.ObservedAt = seen.LatestHandshake, seen.ReceivedBytes, &reported
	}
	switch {
	case seen == nil:
	case seen.LatestHandshake != nil && now.Sub(seen.LatestHandshake.Time) < linkHandshakeAge:
		link.State = stationv1alpha1.NetworkLinkConnected
	case previous.ObservedAt == nil || seen.ReceivedBytes < previous.ReceivedBytes:
		// The first report with a stale handshake, or with a counter the hub
		// started again, only gives the counter to compare the next one with:
		// until then the link keeps the state it had.
		link = stale
		link.State = cmp.Or(previous.State, link.State)
	case !reported.After(previous.ObservedAt.Time):
		link = previous
	case seen.ReceivedBytes > previous.ReceivedBytes:
		link = stale
		link.State = stationv1alpha1.NetworkLinkUnanswered
	case seen.ReceivedBytes == previous.ReceivedBytes && previous.State == stationv1alpha1.NetworkLinkSilent:
		// Nothing moved: the stored counter still serves, and the status is
		// not written again for a newer report time.
		link = previous
	default:
		link = stale
		link.State = stationv1alpha1.NetworkLinkSilent
	}
	link.Since = previous.Since
	if link.State != previous.State {
		link.Since = metav1.NewTime(now)
	}
	return link
}
