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
	facts.OS, facts.Kernel, facts.GPUs, facts.DiskFree, facts.PrivateAddress = read.OS, read.Kernel, read.GPUs, read.DiskFree, read.PrivateAddress
	facts.BundleSHA256, facts.PublicKey = read.BundleSHA256, read.PublicKey
	login := fmt.Sprintf("%s, host key %s; node %s", joinLogin(j), j.Status.HostKey, j.Spec.NodeName)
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
		bundle = "installer sha " + provisioning.ShortDigest(facts.BundleSHA256) + "… (Station API's is " + provisioning.ShortDigest(want) + "…)"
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
	facts := &j.Status.Facts
	route := "Station API " + address
	switch {
	case declared.PublicKey != "" && reached && declared.PublicKey == facts.PublicKey:
		facts.Route = rlarkv1alpha1.NodeJoinRouteTunnelUp
		return route + " reached through the machine's tunnel → the tunnel is not rebuilt", nil
	// A tunnel endpoint given with the join says others dial the machine there (a router forwarding to it): it joins
	// as a hub even when it reaches Station API directly.
	case declared.PublicKey == "" && reached && j.Spec.Machine.TunnelEndpoint == "":
		facts.Route = rlarkv1alpha1.NodeJoinRouteDirect
		return route + " reached directly → no tunnel needed", nil
	}
	facts.Route = rlarkv1alpha1.NodeJoinRouteTunnel
	why := " unreachable"
	switch {
	case reached && declared.PublicKey != "":
		why = " reached, but the machine is declared with another tunnel key"
	case reached:
		why = " reached directly, but a tunnel endpoint was given"
	}
	_, err = joinTunnelEndpoint(j)
	return route + why + " → the machine's own tunnel first", err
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
