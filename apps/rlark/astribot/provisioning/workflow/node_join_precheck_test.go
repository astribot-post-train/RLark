package workflow

import (
	"strings"
	"testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestTheRouteOfAMachineAndItsReason(t *testing.T) {
	const held = "held-key"
	for _, tc := range []struct {
		declaredKey            string
		reached, endpointGiven bool
		route                  rlarkv1alpha1.NodeJoinRoute
		why                    string
	}{
		{"", true, false, rlarkv1alpha1.NodeJoinRouteDirect, "reached directly → no tunnel needed"},
		{"", true, true, rlarkv1alpha1.NodeJoinRouteTunnel, "a tunnel endpoint was given"},
		{"", false, false, rlarkv1alpha1.NodeJoinRouteTunnel, "unreachable"},
		{held, true, true, rlarkv1alpha1.NodeJoinRouteTunnelUp, "the tunnel is not rebuilt"},
		{held, false, false, rlarkv1alpha1.NodeJoinRouteTunnel, "unreachable"},
		{"another-key", true, false, rlarkv1alpha1.NodeJoinRouteTunnel, "declared with another tunnel key"},
	} {
		route, why := routeOf(tc.declaredKey, held, tc.reached, tc.endpointGiven)
		if route != tc.route || !strings.Contains(why, tc.why) {
			t.Errorf("%+v: %s, %q", tc, route, why)
		}
	}
}
