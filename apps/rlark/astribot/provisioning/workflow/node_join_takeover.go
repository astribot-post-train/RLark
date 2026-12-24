package workflow

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
)

// startJoinTunnel starts the join's tunnel from its declared document on a machine the join claims; one that still holds
// an earlier installation is first taken over (authorizeTakeover).
func (g *Service) startJoinTunnel(
	ctx context.Context, machine provisioning.Machine, j *rlark.NodeJoin, document string,
) (string, error) {
	host := joinHostOf(j)
	out, err := machine.Run(ctx, host.script("claim_tunnel"), strings.NewReader(document), nil)
	if err == nil || !hasHostReason(out, "installation_artifacts") {
		return out, err
	}
	inspected, err := g.authorizeTakeover(ctx, machine, j)
	if err != nil {
		return "", fmt.Errorf("verify historical tunnel before reuse: %w", err)
	}
	return machine.Run(ctx, host.script("start_takeover", inspected.variables()...), strings.NewReader(document), nil)
}

// clearJoinTunnel takes the join's tunnel off the machine. A worker left there is reset only once the member's API shows
// its Node absent; a host that no longer names this join is first taken over (authorizeTakeover).
func (g *Service) clearJoinTunnel(ctx context.Context, machine provisioning.Machine, j *rlark.NodeJoin) error {
	host := joinHostOf(j)
	// A removal begun on the machine goes to its end, also when the administrator's browser leaves.
	begun := context.WithoutCancel(ctx)
	out, err := machine.Run(begun, host.script("clear_tunnel", "may_reset_worker", "no"), nil, nil)
	if err != nil && hasHostReason(out, "worker_credentials") {
		if err := g.confirmNativeNodeAbsent(ctx, j); err != nil {
			return err
		}
		out, err = machine.Run(begun, host.script("clear_tunnel", "may_reset_worker", "yes"), nil, nil)
	}
	if err == nil || !hasHostReason(out, "ownership_missing") {
		return err
	}
	inspected, err := g.authorizeTakeover(ctx, machine, j)
	if err != nil {
		return err
	}
	_, err = machine.Run(begun, host.script("clear_takeover", append(inspected.variables(), "may_reset_worker", "no")...), nil, nil)
	return err
}

// hasHostReason reads the embedded host script protocol independently of its diagnostics.
func hasHostReason(output, reason string) bool {
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "reason="+reason {
			return true
		}
	}
	return false
}

// authorizeTakeover serves a machine that joins again: a tunnel, and maybe a worker, are left on it, and the join-tunnel
// marker names an earlier attempt or is not there (it joined by a code, or scanned), so claiming the host refuses it. It
// is the machine behind the pinned SSH host key; a worker on it must be the join's node of the member's own cluster, and
// a live Node (even with another UID) prevents taking it over. It answers what claim_takeover must find unchanged.
func (g *Service) authorizeTakeover(
	ctx context.Context, machine provisioning.Machine, j *rlark.NodeJoin,
) (takeoverInspection, error) {
	// Without a key this join read none on the machine and built no tunnel there: a clear comes here so when the Gateway
	// stopped as the tunnel stage began on a machine that needs none, and what is left there is not the join's to take.
	if j.Status.Facts.PublicKey == "" {
		return takeoverInspection{}, errors.New("historical tunnel has no verified tunnel identity")
	}
	out, err := machine.Run(ctx, joinHostOf(j).script("inspect_takeover"), nil, nil)
	if err != nil {
		return takeoverInspection{}, err
	}
	found := provisioning.OutputValues(out)
	worker, left := found["worker"]
	if left {
		if err := g.verifyResidualWorker(ctx, j, worker); err != nil {
			return takeoverInspection{}, err
		}
	}
	// The document (a NodeConfig) names no key of the machine's own, and the claim replaces it with the declared one. A
	// file there that is no JSON is not what RLark wrote, and the machine is left as it is.
	document, _ := base64.StdEncoding.DecodeString(found["document"])
	if !json.Valid(document) {
		return takeoverInspection{}, errors.New("historical tunnel document is not JSON")
	}
	if err := g.confirmNativeNodeAbsent(ctx, j); err != nil {
		return takeoverInspection{}, err
	}
	return takeoverInspection{worker: worker, markerDigest: found["marker_digest"], documentDigest: found["document_digest"]}, nil
}

// verifyResidualWorker checks that a worker left on the machine, reported as its node's name, a digest of its API server
// and CA, and that server, is the join's node of the member's cluster, or of an earlier cluster of the member's name:
// the same API server name with another CA is a cluster deleted and made again, whose worker the claim resets. The
// digest is for the claim alone, which finds the worker unchanged by it.
func (g *Service) verifyResidualWorker(ctx context.Context, j *rlark.NodeJoin, reported string) error {
	name, rest, _ := strings.Cut(reported, "/")
	_, server, _ := strings.Cut(rest, "/")
	if name != j.Spec.NodeName || server == "" {
		return fmt.Errorf("the historical worker does not identify the requested node")
	}
	var info core.ConfigMap
	found, err := g.memberGet(ctx, j.Spec.ClusterID, "api/v1/namespaces/kube-public/configmaps/cluster-info", &info)
	if err != nil {
		return fmt.Errorf("verify the historical worker's cluster: %w", err)
	}
	if !found {
		return fmt.Errorf("the member API did not provide its native cluster-info")
	}
	config, err := clientcmd.Load([]byte(info.Data["kubeconfig"]))
	if err != nil || len(config.Clusters) != 1 {
		return fmt.Errorf("the member cluster-info does not identify one Kubernetes cluster")
	}
	for _, cluster := range config.Clusters {
		if cluster.Server != server {
			return fmt.Errorf("the historical worker's API server %s is not the member cluster's (%s)", server, cluster.Server)
		}
	}
	return nil
}

// confirmNativeNodeAbsent asks the member's own API whether the join's Node is gone: only a NotFound for that Node
// lets a worker be reset or a tunnel left on the machine be taken over.
func (g *Service) confirmNativeNodeAbsent(ctx context.Context, j *rlark.NodeJoin) error {
	code, body, err := g.memberRead(ctx, j.Spec.ClusterID, "api/v1/nodes/"+j.Spec.NodeName)
	if err != nil {
		return fmt.Errorf("verify historical Node absence: %w", err)
	}
	if code != http.StatusNotFound {
		return fmt.Errorf("member API did not confirm that Node %s is absent (HTTP %d)", j.Spec.NodeName, code)
	}
	// A proxy that does not reach the member answers 404 too, without the Node's name.
	var status metav1.Status
	unread := json.Unmarshal(body, &status)
	missing := ptr.Deref(status.Details, metav1.StatusDetails{})
	ofNode := missing.Kind == "nodes" && missing.Name == j.Spec.NodeName
	if unread != nil || status.Reason != metav1.StatusReasonNotFound || !ofNode {
		return errors.New("member API did not return a native Node NotFound status")
	}
	return nil
}
