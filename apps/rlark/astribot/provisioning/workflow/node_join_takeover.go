package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
)

// authorizeTakeover serves a machine that joins again: a tunnel, and maybe a worker, are left on it, and the join-tunnel
// marker names an earlier attempt or is not there (it joined by a code, or scanned), so claiming the host refuses it. It
// binds the tunnel to the pinned SSH host and the join's WireGuard key, and a worker to the join's node of the member's
// own cluster; a live Node (even with another UID) prevents taking it over. It answers what claim_takeover must find
// unchanged.
func (g *Service) authorizeTakeover(ctx context.Context, machine provisioning.Machine, j *rlark.NodeJoin) (takeoverInspection, error) {
	var inspected takeoverInspection
	// A clear can come here without the key: the Gateway stopped as the tunnel stage began on a machine that needs none.
	if j.Status.Facts.PublicKey == "" {
		return inspected, errors.New("historical tunnel has no verified tunnel identity")
	}
	out, err := machine.Run(ctx, joinHostOf(j).script("inspect_takeover"), nil, nil)
	if err != nil {
		return inspected, err
	}
	if first, rest, _ := strings.Cut(out, "\n"); strings.HasPrefix(first, "worker=") {
		inspected.worker, out = strings.TrimPrefix(first, "worker="), rest
		if err := g.verifyResidualWorker(ctx, j, inspected.worker); err != nil {
			return inspected, err
		}
	}
	markerDigest, document, ok := strings.Cut(out, "\n")
	if !ok || len(markerDigest) != 64 {
		return inspected, errors.New("historical tunnel inspection returned no marker fingerprint")
	}
	// The document (a NodeConfig) names no key of the machine's own: the tunnel key is the one the bundle stage read
	// from the machine, behind its pinned host key, and the claim replaces the document with the declared one.
	if !json.Valid([]byte(document)) {
		return inspected, errors.New("historical tunnel document is not JSON")
	}
	if err := g.confirmNativeNodeAbsent(ctx, j); err != nil {
		return inspected, err
	}
	inspected.markerDigest = markerDigest
	// Machine.Run captures complete lines and can normalize the final newline: hash the shell's representation.
	inspected.documentDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimRight(document, "\n"))))
	return inspected, nil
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
	if err := json.Unmarshal(body, &status); err != nil || status.Reason != metav1.StatusReasonNotFound ||
		status.Details == nil || status.Details.Kind != "nodes" || status.Details.Name != j.Spec.NodeName {
		return errors.New("member API did not return a native Node NotFound status")
	}
	return nil
}
