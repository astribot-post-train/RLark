package camerarelay

import (
	"sync"
	"testing"
)

func TestCameraStreamLimiterEnforcesAndReleasesLimits(t *testing.T) {
	var limiter Limiter
	if !limiter.Acquire("alice", 2, 1) {
		t.Fatal("first stream refused")
	}
	if limiter.Acquire("alice", 2, 1) {
		t.Fatal("per-user limit was not enforced")
	}
	if !limiter.Acquire("bob", 2, 1) {
		t.Fatal("second user stream refused")
	}
	if limiter.Acquire("carol", 2, 1) {
		t.Fatal("global limit was not enforced")
	}
	limiter.Release("alice")
	if !limiter.Acquire("alice", 2, 1) {
		t.Fatal("released slot was not reusable")
	}
}

func TestCameraStreamLimiterConcurrentAcquisitions(t *testing.T) {
	var limiter Limiter
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if limiter.Acquire("shared", 10, 10) {
				mu.Lock()
				accepted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if accepted != 10 {
		t.Fatalf("accepted %d concurrent streams, want 10", accepted)
	}
}
