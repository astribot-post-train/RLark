package workflow

import (
	_ "embed"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"k8s.io/apimachinery/pkg/types"
)

// The scripts a making or a join runs on its machine to claim it, set it up and put it back: shell functions, of which
// each run calls one.
var (
	//go:embed scripts/host-claim.sh
	hostClaimFunctions string
	//go:embed scripts/provision-host.sh
	provisionHostFunctions string
	//go:embed scripts/join-host.sh
	joinHostFunctions string
)

// The marker files that name the attempt a host is held by.
const (
	provisionHostMarker  = "/var/lib/rlark/cluster-provision.uid"
	joinTunnelHostMarker = "/var/lib/rlark/node-join-tunnel.uid"
)

// provisionHostScript calls a function of provision-host.sh for the making of UID owner.
func provisionHostScript(owner types.UID, function string) string {
	return "set -eu\n" + provisioning.Assign("bootstrap", provisioning.BootstrapDir, "marker", provisionHostMarker, "owner", string(owner)) +
		hostClaimFunctions + provisionHostFunctions + function + "\n"
}

// takeoverInspection is what a takeover of a host was authorized on (inspect_takeover): the residual worker's identity,
// if it has one to prove, and the digests of the marker and of the tunnel document.
type takeoverInspection struct{ worker, markerDigest, documentDigest string }

// joinHost is the machine's side of a join: its functions in join-host.sh are called with these values.
type joinHost struct {
	owner types.UID
	// identity is "<cluster>/<node>".
	identity string
	// mayResetWorker lets clear_tunnel reset a worker left on the host, once its Node is proven absent.
	mayResetWorker bool
	inspected      takeoverInspection
}

func joinHostOf(j *rlarkv1alpha1.NodeJoin) joinHost {
	return joinHost{owner: j.UID, identity: j.Spec.ClusterID + "/" + j.Spec.NodeName}
}

// script calls a function of join-host.sh.
func (h joinHost) script(function string) string {
	mayReset := "no"
	if h.mayResetWorker {
		mayReset = "yes"
	}
	return "set -eu\n" + provisioning.Assign("bootstrap", provisioning.BootstrapDir, "marker", joinTunnelHostMarker, "owner", string(h.owner),
		"join_identity", h.identity, "may_reset_worker", mayReset,
		"inspected_worker", h.inspected.worker, "inspected_marker", h.inspected.markerDigest, "inspected_document", h.inspected.documentDigest) +
		hostClaimFunctions + joinHostFunctions + function + "\n"
}
