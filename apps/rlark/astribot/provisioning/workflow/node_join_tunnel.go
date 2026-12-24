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

// tunnelStatusScript prints the tunnel's own status as one value.
const tunnelStatusScript = "/opt/rlark/bin/station-gateway --config /etc/rlark/station/bootstrap.json --status 2>/dev/null | sed 's/^/status=/'\n"

// joinClock is the time the tunnel's wait judges by.
var joinClock = time.Now

// tunnel starts the machine's own tunnel and waits for it on the evidence (tunnelWait).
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
	host := joinHostOf(j)
	out, err := machine.Run(ctx, host.script("claim_tunnel"), strings.NewReader(document), nil)
	if err != nil && hasHostReason(out, "installation_artifacts") {
		if host.inspected, err = r.g.authorizeTakeover(ctx, machine, j); err != nil {
			return "", fmt.Errorf("verify historical tunnel before reuse: %w", err)
		}
		out, err = machine.Run(ctx, host.script("start_takeover"), strings.NewReader(document), nil)
	}
	if err != nil {
		return "", err
	}
	started := provisioning.LastLine(out, "tunnel service started")
	// The wait counts from here, not from the declaration: a retry after the network was repaired waits as long.
	readback, err := tunnelWait{g: r.g, machine: machine, self: host.identity, document: document, endpoint: endpoint, since: joinClock(), facts: &j.Status.Facts,
		say: func(message string) { r.line(ctx, stageTunnel, message) }}.await(ctx)
	return started + "; " + readback, err
}

// tunnelWait is a machine's wait for its tunnel.
type tunnelWait struct {
	g       *Service
	machine provisioning.Machine
	// self is "<cluster>/<node>", document the tunnel document it runs on, endpoint where others dial it.
	self, document, endpoint string
	// since is when the wait began.
	since time.Time
	// facts get the time each step was seen; say is told where the wait stands.
	facts *rlarkv1alpha1.NodeJoinFacts
	say   func(string)
}

// await waits until Station API answers the machine at its tunnel address, which is what a code's line redeems through
// and what the machine's control plane is reached by. It fails on what stationidentity.JudgePropagation reads from the
// evidence of each round, and after PropagationLongest and tunnelAnswerWithin from since whatever it reads.
func (w tunnelWait) await(ctx context.Context) (string, error) {
	address := w.g.stationBootstrap.TunnelAddress()
	state := stationidentity.PropagationState{Since: w.since}
	enrolled := stationidentity.EnrolledKeys(w.g.stationClient)
	var shaken time.Time
	for {
		seen, err := w.look(ctx, address, enrolled)
		if err != nil {
			return "", err
		}
		if seen.shaken && shaken.IsZero() {
			shaken = seen.at
		}
		message, verdict := stationidentity.JudgePropagation(&state, seen.peers, seen.handshakes, seen.keepalive, w.endpoint, seen.at)
		waited := seen.at.Sub(w.since)
		if seen.answered {
			addTiming(w.facts, "Station API answered through the tunnel", seen.at)
			return fmt.Sprintf("%s; Station API %s answered through the tunnel; %s; took %s", message, address, describeTimings(w.facts.Timings), waited.Round(time.Second)), nil
		}
		switch {
		case verdict != nil:
		case !shaken.IsZero() && seen.at.Sub(shaken) > tunnelAnswerWithin:
			verdict = fmt.Errorf("the tunnel has shaken hands, but Station API %s did not answer through it within %s: %s", address, tunnelAnswerWithin, message)
		// The longest the evidence allows, whatever it says: the wait does not hold its stage Running.
		case waited > stationidentity.PropagationLongest+tunnelAnswerWithin:
			verdict = fmt.Errorf("station API %s did not answer through the tunnel within %s: %s", address, stationidentity.PropagationLongest+tunnelAnswerWithin, message)
		}
		if verdict != nil {
			return describeTimings(w.facts.Timings), verdict
		}
		w.say(message)
		time.Sleep(joinWaitStep)
	}
}

// tunnelEvidence is what one round of the wait saw.
type tunnelEvidence struct {
	at         time.Time
	peers      []stationidentity.PeerPropagation
	handshakes map[string]time.Time
	keepalive  time.Duration
	// shaken: a peer of the document has shaken hands; answered: Station API was reached at its tunnel address.
	shaken, answered bool
}

// look reads the machine's handshakes and, for every peer the machine's document dials, whether the peer's latest report
// names the machine (its tunnel has taken the machine's key). The packets of its probe make the machine's kernel shake
// hands again, which it stops doing 90 s after an unanswered try.
func (w tunnelWait) look(ctx context.Context, address string, enrolled *stationidentity.KeyIndex) (tunnelEvidence, error) {
	out, err := w.machine.Run(ctx, tunnelStatusScript+reachProbe(address), nil, nil)
	if err != nil {
		return tunnelEvidence{}, err
	}
	values := provisioning.OutputValues(out)
	seen := tunnelEvidence{handshakes: handshakesOf(values["status"]), answered: values["reached"] == "yes"}
	if seen.peers, seen.keepalive, err = stationidentity.Propagation(ctx, w.g.stationClient, enrolled, w.self, w.document); err != nil {
		return seen, err
	}
	seen.at = joinClock()
	for _, peer := range seen.peers {
		if peer.HasKey {
			addTiming(w.facts, peer.Name+" has the key", seen.at)
		}
		if at, ok := seen.handshakes[peer.PublicKey]; ok {
			addTiming(w.facts, peer.Name+" first handshake", at)
			seen.shaken = true
		}
	}
	return seen, nil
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
