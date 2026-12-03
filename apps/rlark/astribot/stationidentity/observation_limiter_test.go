package stationidentity

import (
	"testing"
	"time"
)

func TestNodeLimiterBoundsEachNodeByItself(t *testing.T) {
	limiter := &NodeLimiter{Rate: 1, Burst: 2}
	start := time.Unix(1000, 0)
	evidence := validEvidence()
	for range 2 {
		if !limiter.Allow(evidence, start) {
			t.Fatal("request within the burst was refused")
		}
	}
	if limiter.Allow(evidence, start) {
		t.Fatal("request beyond the burst was allowed")
	}
	other := evidence
	other.NodeUID = "other-node"
	if !limiter.Allow(other, start) {
		t.Fatal("one node used up another's requests")
	}
	if !limiter.Allow(evidence, start.Add(time.Second)) {
		t.Fatal("token bucket did not refill")
	}
}
