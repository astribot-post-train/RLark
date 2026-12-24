package workflow

import (
	_ "embed"
	"net"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/astribot/station/sshlogin"
	"k8s.io/apimachinery/pkg/types"
)

// The scripts a making or a join runs on its machine: shell functions, of which a run calls those it needs.
var (
	//go:embed scripts/host-claim.sh
	hostClaimFunctions string
	//go:embed scripts/provision-host.sh
	provisionHostFunctions string
	//go:embed scripts/join-host.sh
	joinHostFunctions string
	//go:embed scripts/join-unit.sh
	joinUnitFunctions string
	//go:embed scripts/station-reach.sh
	stationReachFunctions string
)

// The marker files that name the attempt a host is held by.
const (
	provisionHostMarker  = "/var/lib/rlark/cluster-provision.uid"
	joinTunnelHostMarker = "/var/lib/rlark/node-join-tunnel.uid"
)

// provisionHostScript calls a function of provision-host.sh for the making of UID owner.
func provisionHostScript(owner types.UID, function string) string {
	return "set -eu\n" + sshlogin.Assign("bootstrap", provisioning.BootstrapDir, "marker", provisionHostMarker, "owner", string(owner)) +
		hostClaimFunctions + provisionHostFunctions + function + "\n"
}

// takeoverInspection is what a takeover of a host was authorized on (inspect_takeover): the residual worker's identity,
// if it has one to prove, and the digests of the marker and of the tunnel document.
type takeoverInspection struct{ worker, markerDigest, documentDigest string }

// variables are the shell variables by which claim_takeover finds the host as it was inspected.
func (i takeoverInspection) variables() []string {
	return []string{"inspected_worker", i.worker, "inspected_marker", i.markerDigest, "inspected_document", i.documentDigest}
}

// joinHost is the machine's side of a join: whose the host is when a function of join-host.sh has claimed it.
type joinHost struct {
	owner types.UID
	// identity is "<cluster>/<node>".
	identity string
}

func joinHostOf(j *rlarkv1alpha1.NodeJoin) joinHost {
	return joinHost{owner: j.UID, identity: j.Spec.ClusterID + "/" + j.Spec.NodeName}
}

// script calls a function of join-host.sh with the shell variables it takes, names and values in turn.
func (h joinHost) script(function string, variables ...string) string {
	return "set -eu\n" + sshlogin.Assign("bootstrap", provisioning.BootstrapDir, "marker", joinTunnelHostMarker,
		"owner", string(h.owner), "join_identity", h.identity) +
		sshlogin.Assign(variables...) + hostClaimFunctions + joinHostFunctions + function + "\n"
}

// joinUnitScript calls a function of join-unit.sh for the join; start_unit alone takes a command, the code's line.
func joinUnitScript(j *rlarkv1alpha1.NodeJoin, function, command string) string {
	return sshlogin.Assign("unit", sshJoinUnit, "log", sshJoinLog, "owner", string(j.UID), "command", command,
		"attempt_prefix", joinAttemptLogPrefix, "node_uid_prefix", joinNodeUIDLogPrefix, "exit_prefix", sshJoinExit) +
		joinUnitFunctions + function + "\n"
}

// stationReachScript calls functions of station-reach.sh for Station API's address (host:port).
func stationReachScript(address, functions string) string {
	host, port, _ := net.SplitHostPort(address)
	return sshlogin.Assign("station_host", host, "station_port", port) + stationReachFunctions + functions + "\n"
}
