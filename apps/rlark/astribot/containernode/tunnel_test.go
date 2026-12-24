package containernode

import (
	"context"
	"testing"
	"time"
)

func TestTunnelAddressWaitsForTheInterface(t *testing.T) {
	address, err := (&machine{cfg: Config{TunnelInterface: "lo"}}).tunnelAddress(context.Background())
	if err != nil || address != "127.0.0.1" {
		t.Fatalf("lo: %q %v", address, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if _, err := (&machine{cfg: Config{TunnelInterface: "st-none0"}}).tunnelAddress(ctx); err == nil {
		t.Fatal("an interface that never comes gave an address")
	}
}
