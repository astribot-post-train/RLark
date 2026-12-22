package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

// tunnelAnswerWithin is how long Station API may stay silent through a tunnel whose peers have shaken hands.
const tunnelAnswerWithin = 2 * time.Minute

// joinClock is the time the tunnel's wait judges by.
var joinClock = time.Now

// tunnel starts the machine's own tunnel and waits for it on the evidence (awaitTunnel).
func (r *nodeJoinRun) tunnel(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	if err := routeSkip(j.Status.Facts.Route); err != nil {
		return "", err
	}
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	network, err := r.g.siteNetwork(ctx)
	if err != nil {
		return "", err
	}
	document := provisioning.Declared(network, j.Spec.ClusterID, j.Spec.NodeName)
	if document == "" {
		return "", fmt.Errorf("SiteNetwork status.declared has no tunnel document for %s: station-controller has not taken the declaration", j.Spec.NodeName)
	}
	endpoint, err := joinTunnelEndpoint(j)
	if err != nil {
		return "", err
	}
	params := hostScriptParams{Owner: string(j.UID), Identity: j.Spec.ClusterID + "/" + j.Spec.NodeName}
	out, err := machine.Run(ctx, hostScript("claim-join-tunnel", params), strings.NewReader(document), nil)
	if err != nil && hasHostReason(out, "installation_artifacts") {
		// A host joined before the join-tunnel marker existed (authorizeLegacyTunnel).
		if params, err = r.g.authorizeLegacyTunnel(ctx, machine, j); err != nil {
			return "", fmt.Errorf("verify historical tunnel before reuse: %w", err)
		}
		out, err = machine.Run(ctx, hostScript("start-legacy-tunnel", params), strings.NewReader(document), nil)
	}
	if err != nil {
		return "", err
	}
	started := provisioning.LastLine(out, "tunnel service started")
	// The wait counts from here, not from the declaration: a retry after the network was repaired waits as long.
	readback, err := r.g.awaitTunnel(ctx, machine, j.Spec.ClusterID+"/"+j.Spec.NodeName, document, endpoint, joinClock(), &j.Status.Facts,
		func(message string) { r.line(ctx, stageTunnel, message) })
	return started + "; " + readback, err
}

// awaitTunnel waits until Station API answers the machine self ("<cluster>/<node>") at its tunnel address, which is
// what a code's line redeems through and what the machine's control plane is reached by. Each round it reads the
// machine's handshakes and, for every peer the machine's document dials, whether the peer's latest report names the
// machine (its tunnel has taken the machine's key); the packets of the probe make the machine's kernel shake hands
// again, which it stops doing 90 s after an unanswered try. It fails on what stationidentity.JudgePropagation reads
// from that evidence, and after PropagationLongest and tunnelAnswerWithin from since whatever it reads; it records
// when each step was seen in facts.Timings and says where the wait stands.
func (g *Service) awaitTunnel(ctx context.Context, machine provisioning.Machine, self, document, endpoint string, since time.Time,
	facts *rlarkv1alpha1.NodeJoinFacts, say func(string)) (string, error) {
	address := g.stationBootstrap.TunnelAddress()
	state := stationidentity.PropagationState{Since: since}
	enrolled := stationidentity.EnrolledKeys(g.stationClient)
	probe := `/opt/rlark/bin/station-gateway --config /etc/rlark/station/bootstrap.json --status 2>/dev/null | sed 's/^/status=/'
` + reachProbe(address)
	var shaken time.Time
	for {
		out, err := machine.Run(ctx, probe, nil, nil)
		if err != nil {
			return "", err
		}
		values := provisioning.OutputValues(out)
		handshakes := handshakesOf(values["status"])
		peers, keepalive, err := stationidentity.Propagation(ctx, g.stationClient, enrolled, self, document)
		if err != nil {
			return "", err
		}
		now := joinClock()
		for _, peer := range peers {
			if peer.HasKey {
				addTiming(facts, peer.Name+" has the key", now)
			}
			if at, ok := handshakes[peer.PublicKey]; ok {
				addTiming(facts, peer.Name+" first handshake", at)
				if shaken.IsZero() {
					shaken = now
				}
			}
		}
		message, verdict := stationidentity.JudgePropagation(&state, peers, handshakes, keepalive, endpoint, now)
		if values["reached"] == "yes" {
			addTiming(facts, "Station API answered through the tunnel", now)
			return fmt.Sprintf("%s; Station API %s answered through the tunnel; %s; took %s", message, address, describeTimings(facts.Timings), now.Sub(since).Round(time.Second)), nil
		}
		if verdict != nil {
			return describeTimings(facts.Timings), verdict
		}
		if !shaken.IsZero() && now.Sub(shaken) > tunnelAnswerWithin {
			return describeTimings(facts.Timings), fmt.Errorf("the tunnel has shaken hands, but Station API %s did not answer through it within %s: %s", address, tunnelAnswerWithin, message)
		}
		// The longest the evidence allows, whatever it says: the wait does not hold its stage Running.
		if now.Sub(since) > stationidentity.PropagationLongest+tunnelAnswerWithin {
			return describeTimings(facts.Timings), fmt.Errorf("station API %s did not answer through the tunnel within %s: %s", address, stationidentity.PropagationLongest+tunnelAnswerWithin, message)
		}
		say(message)
		time.Sleep(joinWaitStep)
	}
}

// handshakesOf reads station-gateway's status: when each peer, by its key, last shook hands.
func handshakesOf(status string) map[string]time.Time {
	var parsed struct {
		Peers []struct {
			PublicKey     string     `json:"publicKey"`
			LastHandshake *time.Time `json:"lastHandshake"`
		} `json:"peers"`
	}
	_ = json.Unmarshal([]byte(status), &parsed)
	handshakes := map[string]time.Time{}
	for _, peer := range parsed.Peers {
		if peer.LastHandshake != nil {
			handshakes[peer.PublicKey] = *peer.LastHandshake
		}
	}
	return handshakes
}

// describeTimings is the join's moments as one line.
func describeTimings(timings []rlarkv1alpha1.NodeJoinTiming) string {
	parts := make([]string, 0, len(timings))
	for _, t := range timings {
		parts = append(parts, t.Event+" "+t.At.Local().Format("15:04:05"))
	}
	return strings.Join(parts, ", ")
}

// hasHostReason reads the embedded host script protocol independently of its diagnostics.
func hasHostReason(output, reason string) bool {
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "reason="+reason {
			return true
		}
	}
	return false
}

// reachProbe is a machine's line that says whether it opens a TCP connection to address (host:port). A bash socket,
// not curl: a machine may have no curl, or a proxy in its environment that would carry the request elsewhere.
func reachProbe(address string) string {
	host, port, _ := net.SplitHostPort(address)
	return "timeout 10 bash -c 'exec 3<>/dev/tcp/" + host + "/" + port + "' 2>/dev/null && echo reached=yes || echo reached=no\n"
}
