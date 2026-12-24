package workflow

import (
	"context"
	"fmt"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
)

func (r *nodeJoinRun) precheck(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	read, readback, err := provisioning.ReadMachine(ctx, machine, joinDiskFloor)
	facts := &j.Status.Facts
	facts.OS, facts.Kernel, facts.GPUs = read.OS, read.Kernel, read.GPUs
	facts.DiskFree, facts.PrivateAddress = read.DiskFree, read.PrivateAddress
	facts.BundleSHA256, facts.PublicKey = read.BundleSHA256, read.PublicKey
	login := fmt.Sprintf("%s, host key %s; node %s", joinLoginOf(j), j.Status.HostKey, j.Spec.NodeName)
	if err != nil {
		return login + "; " + readback, err
	}
	cluster, node := j.Spec.ClusterID, j.Spec.NodeName
	if taken, err := r.g.nodeNameTaken(ctx, node); err != nil {
		return login, err
	} else if taken != nil && taken.cluster != cluster {
		return login, fmt.Errorf("a node named %s is already %s: choose another node name", node, taken)
	}
	want, err := r.g.stationBootstrap.BundleDigest(ctx)
	if err != nil {
		return login, fmt.Errorf("read the installer's sha256 from Station API: %w", err)
	}
	bundle := "no installer on the machine"
	switch {
	case facts.BundleSHA256 == want:
		bundle = "installer sha " + provisioning.ShortDigest(want) + "… (the same as Station API's)"
	case facts.BundleSHA256 != "":
		bundle = fmt.Sprintf("installer sha %s… (Station API's is %s…)",
			provisioning.ShortDigest(facts.BundleSHA256), provisioning.ShortDigest(want))
	}
	route, err := r.joinRoute(ctx, machine, j)
	if err != nil {
		return login + "; " + route, err
	}
	return strings.Join([]string{login, readback, bundle, route}, "; "), nil
}

// joinRoute finds how the machine reaches Station API, and records it in the join's facts: through its own tunnel
// already up (declared with the key it has), directly, or through a tunnel the join is to build.
func (r *nodeJoinRun) joinRoute(ctx context.Context, machine provisioning.Machine, j *rlarkv1alpha1.NodeJoin) (string, error) {
	network, err := r.g.siteNetwork(ctx)
	if err != nil {
		return "", err
	}
	// The address the code's line will redeem through (joinCommand): the tunnel's, for a machine declared with its
	// key; else the bootstrap address.
	declared, _ := provisioning.DeclaredNode(network, j.Spec.ClusterID, j.Spec.NodeName)
	address := r.g.stationBootstrap.Address()
	if declared.PublicKey != "" {
		address = r.g.stationBootstrap.TunnelAddress()
	}
	out, err := machine.Run(ctx, stationReachScript(address, "probe_reach"), nil, nil)
	reached := err == nil && provisioning.OutputValues(out)["reached"] == "yes"
	route, why := routeOf(declared.PublicKey, j.Status.Facts.PublicKey, reached, j.Spec.Machine.TunnelEndpoint != "")
	j.Status.Facts.Route = route
	readback := "Station API " + address + " " + why
	if route != rlarkv1alpha1.NodeJoinRouteTunnel {
		return readback, nil
	}
	if endpoint := joinTunnelEndpoint(j); !provisioning.ValidTunnelEndpoint(endpoint) {
		return readback, fmt.Errorf("the machine joins through its own tunnel and %s is no IPv4 ip:port: "+
			"a machine logged in to by host name needs a tunnel endpoint", endpoint)
	}
	return readback, nil
}

// routeOf is the route of a machine that holds the tunnel key heldKey, and why. declaredKey is the key it is declared
// with, if it is; reached is whether it reaches the address its code redeems through.
func routeOf(declaredKey, heldKey string, reached, endpointGiven bool) (rlarkv1alpha1.NodeJoinRoute, string) {
	const ownTunnel = " → the machine's own tunnel first"
	switch {
	case !reached:
		return rlarkv1alpha1.NodeJoinRouteTunnel, "unreachable" + ownTunnel
	case declaredKey != "" && declaredKey == heldKey:
		return rlarkv1alpha1.NodeJoinRouteTunnelUp, "reached through the machine's tunnel → the tunnel is not rebuilt"
	case declaredKey != "":
		return rlarkv1alpha1.NodeJoinRouteTunnel, "reached, but the machine is declared with another tunnel key" + ownTunnel
	// A tunnel endpoint given with the join says others dial the machine there (a router forwarding to it): it joins
	// as a hub even when it reaches Station API directly.
	case endpointGiven:
		return rlarkv1alpha1.NodeJoinRouteTunnel, "reached directly, but a tunnel endpoint was given" + ownTunnel
	}
	return rlarkv1alpha1.NodeJoinRouteDirect, "reached directly → no tunnel needed"
}

// routeSkip is the reason a stage of the tunnel has nothing to do on a machine of route.
func routeSkip(route rlarkv1alpha1.NodeJoinRoute) error {
	if route == rlarkv1alpha1.NodeJoinRouteDirect {
		return skipped("the machine reaches Station API directly and needs no tunnel")
	}
	if route == rlarkv1alpha1.NodeJoinRouteTunnelUp {
		return skipped("the machine's tunnel is up, with the key declared for it")
	}
	return nil
}
