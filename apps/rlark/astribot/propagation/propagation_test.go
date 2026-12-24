package propagation

import (
	"strings"
	"testing"
	"time"
)

func TestJudgePropagationWaitsOnEvidenceAndFailsOnIt(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	seen := func(at time.Time) *time.Time { return &at }
	peers := func(now time.Time, keyed ...bool) []Peer {
		var out []Peer
		for i, has := range keyed {
			out = append(out, Peer{Name: []string{"a/hub-1", "b/hub-2"}[i], PublicKey: []string{"k1", "k2"}[i], ObservedAt: seen(now.Add(-5 * time.Second)), HasKey: has})
		}
		return out
	}
	state := &State{Since: start}
	// Peers take the key one by one: no failure while they do.
	if verdict := state.Judge(Evidence{Peers: peers(start.Add(30*time.Second), true, false), Keepalive: 25 * time.Second, At: start.Add(30 * time.Second)}, "1.2.3.4:51821"); verdict.Failure != "" || !strings.Contains(verdict.Message, "1/2（等 b/hub-2）") {
		t.Fatalf("%+v", verdict)
	}
	if verdict := state.Judge(Evidence{Peers: peers(start.Add(90*time.Second), true, true), Keepalive: 25 * time.Second, At: start.Add(90 * time.Second)}, "1.2.3.4:51821"); verdict.Failure != "" {
		t.Fatal(verdict.Failure)
	}
	// Every peer has the key and none shakes hands within two keepalives and 15 s of the last one taking it.
	verdict := state.Judge(Evidence{Peers: peers(start.Add(156*time.Second), true, true), Keepalive: 25 * time.Second, At: start.Add(156 * time.Second)}, "1.2.3.4:51821")
	if verdict.Failure == "" || !strings.Contains(verdict.Failure, "UDP 1.2.3.4:51821") {
		t.Fatalf("%+v", verdict)
	}
	// A handshake of the node's own ends that.
	if verdict := state.Judge(Evidence{Peers: peers(start.Add(156*time.Second), true, true), Handshakes: map[string]time.Time{"k1": start.Add(150 * time.Second)}, Keepalive: 25 * time.Second, At: start.Add(156 * time.Second)}, ""); verdict.Failure != "" || !strings.Contains(verdict.Message, "握手：a/hub-1") {
		t.Fatalf("%+v", verdict)
	}
	// Peers without a fresh report are waited for, up to Longest.
	silent := []Peer{{Name: "c/hub-3", PublicKey: "k3"}}
	quiet := &State{Since: start}
	if verdict := quiet.Judge(Evidence{Peers: silent, At: start.Add(10 * time.Minute)}, ""); verdict.Failure != "" {
		t.Fatal(verdict.Failure)
	}
	if verdict := quiet.Judge(Evidence{Peers: silent, At: start.Add(Longest + time.Second)}, ""); verdict.Failure == "" || !strings.Contains(verdict.Failure, "无报告：c/hub-3") {
		t.Fatalf("%+v", verdict)
	}
	// A silent peer's last report of a handshake, with an earlier machine of the same name, says nothing of now.
	stale := []Peer{{Name: "c/hub-3", PublicKey: "k3", ObservedAt: seen(start.Add(-time.Hour)), HasKey: true, Handshake: seen(start.Add(-time.Hour))}}
	if verdict := (&State{Since: start}).Judge(Evidence{Peers: stale, At: start.Add(Longest + time.Second)}, ""); verdict.Failure == "" || !strings.Contains(verdict.Failure, "无报告：c/hub-3") {
		t.Fatalf("%+v", verdict)
	}
}
