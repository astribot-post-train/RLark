package stationidentity

import (
	"strings"
	"testing"
	"time"
)

func TestJudgePropagationWaitsOnEvidenceAndFailsOnIt(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	seen := func(at time.Time) *time.Time { return &at }
	peers := func(now time.Time, keyed ...bool) []PeerPropagation {
		var out []PeerPropagation
		for i, has := range keyed {
			out = append(out, PeerPropagation{Name: []string{"a/hub-1", "b/hub-2"}[i], PublicKey: []string{"k1", "k2"}[i], ObservedAt: seen(now.Add(-5 * time.Second)), HasKey: has})
		}
		return out
	}
	state := &PropagationState{Since: start}
	// Peers take the key one by one: no failure while they do.
	if message, err := JudgePropagation(state, peers(start.Add(30*time.Second), true, false), nil, 25*time.Second, "1.2.3.4:51821", start.Add(30*time.Second)); err != nil || !strings.Contains(message, "1/2（等 b/hub-2）") {
		t.Fatalf("%q %v", message, err)
	}
	if _, err := JudgePropagation(state, peers(start.Add(90*time.Second), true, true), nil, 25*time.Second, "1.2.3.4:51821", start.Add(90*time.Second)); err != nil {
		t.Fatal(err)
	}
	// Every peer has the key and none shakes hands within two keepalives and 15 s of the last one taking it.
	_, err := JudgePropagation(state, peers(start.Add(156*time.Second), true, true), nil, 25*time.Second, "1.2.3.4:51821", start.Add(156*time.Second))
	if err == nil || !strings.Contains(err.Error(), "UDP 1.2.3.4:51821") {
		t.Fatalf("err %v", err)
	}
	// A handshake of the node's own ends that.
	if message, err := JudgePropagation(state, peers(start.Add(156*time.Second), true, true), map[string]time.Time{"k1": start.Add(150 * time.Second)}, 25*time.Second, "", start.Add(156*time.Second)); err != nil || !strings.Contains(message, "握手：a/hub-1") {
		t.Fatalf("%q %v", message, err)
	}
	// Peers without a fresh report are waited for, up to PropagationLongest.
	silent := []PeerPropagation{{Name: "c/hub-3", PublicKey: "k3"}}
	quiet := &PropagationState{Since: start}
	if _, err := JudgePropagation(quiet, silent, nil, 0, "", start.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := JudgePropagation(quiet, silent, nil, 0, "", start.Add(PropagationLongest+time.Second)); err == nil || !strings.Contains(err.Error(), "无报告：c/hub-3") {
		t.Fatalf("err %v", err)
	}
	// A silent peer's last report of a handshake, with an earlier machine of the same name, says nothing of now.
	stale := []PeerPropagation{{Name: "c/hub-3", PublicKey: "k3", ObservedAt: seen(start.Add(-time.Hour)), HasKey: true, Handshake: seen(start.Add(-time.Hour))}}
	if _, err := JudgePropagation(&PropagationState{Since: start}, stale, nil, 0, "", start.Add(PropagationLongest+time.Second)); err == nil || !strings.Contains(err.Error(), "无报告：c/hub-3") {
		t.Fatalf("err %v", err)
	}
}
