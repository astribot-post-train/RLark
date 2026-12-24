package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

// tunnelAnswerWithin is how long Station API may stay silent through a tunnel whose peers have shaken hands.
const tunnelAnswerWithin = 2 * time.Minute

// tunnel starts the machine's own tunnel and waits for it on the evidence (tunnelWait).
func (r *nodeJoinRun) tunnel(ctx context.Context) (string, error) {
	j := r.j
	if err := routeSkip(j.Status.Facts.Route); err != nil {
		return "", err
	}
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	document, err := r.g.takenDeclaration(ctx, j.Spec.ClusterID, j.Spec.NodeName)
	if err != nil {
		return "", err
	}
	out, err := r.g.startJoinTunnel(ctx, machine, j, document)
	if err != nil {
		return "", err
	}
	started := provisioning.LastLine(out, "tunnel service started")
	wait := tunnelWait{
		run: r.stagedRun, stage: stageTunnel, self: joinIdentity(j), document: document,
		endpoint: joinTunnelEndpoint(j), timings: j.Status.Facts.Timings,
	}
	readback, err := wait.await(ctx)
	j.Status.Facts.Timings = wait.timings
	return started + "; " + readback, err
}

// takenDeclaration is the first tunnel document of a node declared by its key, which station-controller published when
// it took the declaration.
func (g *Service) takenDeclaration(ctx context.Context, cluster, node string) (string, error) {
	network, err := g.siteNetwork(ctx)
	if err != nil {
		return "", err
	}
	document := provisioning.Declared(network, cluster, node)
	if document == "" {
		return "", fmt.Errorf("SiteNetwork status.declared has no tunnel document for %s: "+
			"station-controller has not taken the declaration", node)
	}
	return document, nil
}

// tunnelWait is a run's wait for the tunnel it has just started on its machine; the stage says where the wait stands.
type tunnelWait struct {
	run   *stagedRun
	stage string
	// self is "<cluster>/<node>", document the tunnel document it runs on, endpoint where others dial it.
	self, document, endpoint string
	// since is when await began, not the declaration: a retry after the network was repaired waits as long.
	since time.Time
	// timings are the moments of the run so far, to which the wait adds those it sees.
	timings []rlarkv1alpha1.NodeJoinTiming
}

// await waits until Station API answers the machine at its tunnel address, which is what a code's line redeems through
// and what the machine's control plane is reached by. It fails on what stationidentity.JudgePropagation reads from the
// evidence of each round, and after PropagationLongest and tunnelAnswerWithin from since whatever it reads.
func (w *tunnelWait) await(ctx context.Context) (string, error) {
	address := w.run.g.stationBootstrap.TunnelAddress()
	w.since = w.run.g.now()
	state := stationidentity.PropagationState{Since: w.since}
	enrolled := stationidentity.EnrolledKeys(w.run.g.stationClient)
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
			addTiming(&w.timings, "Station API answered through the tunnel", seen.at)
			return fmt.Sprintf("%s; Station API %s answered through the tunnel; %s; took %s",
				message, address, describeTimings(w.timings), waited.Round(time.Second)), nil
		}
		if verdict == nil {
			verdict = w.overdue(address, message, seen.at, shaken)
		}
		if verdict != nil {
			return describeTimings(w.timings), verdict
		}
		w.run.line(ctx, w.stage, message)
		time.Sleep(w.run.g.waitStep)
	}
}

// overdue ends a wait in which Station API has stayed silent too long, at a time when the evidence (message) names no
// fault: since a peer first shook hands (shaken, zero before that), or in all.
func (w *tunnelWait) overdue(address, message string, at, shaken time.Time) error {
	// The longest the evidence allows, whatever it says: the wait does not hold its stage Running.
	const longest = stationidentity.PropagationLongest + tunnelAnswerWithin
	if !shaken.IsZero() && at.Sub(shaken) > tunnelAnswerWithin {
		return fmt.Errorf("the tunnel has shaken hands, but Station API %s did not answer through it within %s: %s",
			address, tunnelAnswerWithin, message)
	}
	if at.Sub(w.since) > longest {
		return fmt.Errorf("station API %s did not answer through the tunnel within %s: %s", address, longest, message)
	}
	return nil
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
func (w *tunnelWait) look(ctx context.Context, address string, enrolled *stationidentity.KeyIndex) (tunnelEvidence, error) {
	out, err := w.run.machine.Run(ctx, stationReachScript(address, "tunnel_status\nprobe_reach"), nil, nil)
	if err != nil {
		return tunnelEvidence{}, err
	}
	values := provisioning.OutputValues(out)
	seen := tunnelEvidence{handshakes: handshakesOf(values["status"]), answered: values["reached"] == "yes"}
	if seen.peers, seen.keepalive, err = stationidentity.Propagation(ctx, w.run.g.stationClient, enrolled, w.self, w.document); err != nil {
		return seen, err
	}
	seen.at = w.run.g.now()
	for _, peer := range seen.peers {
		if peer.HasKey {
			addTiming(&w.timings, peer.Name+" has the key", seen.at)
		}
		if at, ok := seen.handshakes[peer.PublicKey]; ok {
			addTiming(&w.timings, peer.Name+" first handshake", at)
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
