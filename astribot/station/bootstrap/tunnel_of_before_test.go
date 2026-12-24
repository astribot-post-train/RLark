package main

import (
	"strings"
	"testing"
)

// A machine that joins under another tunnel address than the one its interface holds from an earlier join (removed, then
// joined under another name, it would go on over the tunnel of before while the site network routes it at the new
// address) has that interface removed before the tunnel service starts; one that holds this join's address, or none, is
// left as it is. The join goes on only if the interface then holds its address, also when a peer has answered.
func TestTheTunnelInterfaceOfAnEarlierJoinIsRemoved(t *testing.T) {
	for name, test := range map[string]struct {
		held, joins    string
		removed, fails bool
	}{
		"another address":  {"198.18.99.7/32", "198.18.99.8", true, true},
		"the same address": {"198.18.99.8/32", "198.18.99.8", false, false},
		"no interface":     {"", "198.18.99.8", false, true},
		"a longer address": {"198.18.99.80/32", "198.18.99.8", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			h.command("ip", `case "$*" in "-4 -o addr show dev st-wg0") [ -z "$HELD" ] || echo "4: st-wg0    inet $HELD scope global st-wg0" ;; esac`)
			h.command("station-gateway", "")
			// The functions alone: what follows them runs the installation.
			output, err := h.run(`sed '/^modprobe wireguard/,$d' install.sh > functions.sh; . ./functions.sh
tunnel_service() { echo service >> `+h.path("calls")+`; }; install_tunnel`,
				"HELD="+test.held, "TUNNEL_ADDRESS="+test.joins, "TUNNEL_INTERFACE=st-wg0", "JOIN_API_SERVER=cp.test:6443")
			before, _, started := strings.Cut(h.calls(), "service\n")
			if !started || strings.Contains(before, "ip link del st-wg0") != test.removed {
				t.Fatalf("removed before the service starts: want %v:\n%s\n%s", test.removed, h.calls(), output)
			}
			if test.fails != (err != nil) || test.fails != strings.Contains(output, "does not hold this join's tunnel address") {
				t.Fatalf("%v, want a failure %v:\n%s", err, test.fails, output)
			}
		})
	}
}
