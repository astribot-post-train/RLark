package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// authorizeLegacyTunnel serves hosts joined before the join-tunnel marker (/var/lib/rlark/node-join-tunnel.uid)
// existed: their tunnel, and maybe a worker, are there without a marker, so claiming the host refuses them. It binds
// such a tunnel to the pinned SSH host and the join's WireGuard key, and a worker to the join's node of the member's
// own cluster; a live Node (even with another UID) prevents taking it over. It answers what the takeover
// (claim-legacy-tunnel) must find unchanged.
func (g *Service) authorizeLegacyTunnel(ctx context.Context, machine provisioning.Machine, j *rlark.NodeJoin) (hostScriptParams, error) {
	params := hostScriptParams{Owner: string(j.UID), Identity: j.Spec.ClusterID + "/" + j.Spec.NodeName}
	if j.Status.Facts.PublicKey == "" || j.Status.HostKey == "" {
		return params, errors.New("historical tunnel has no verified host key or tunnel identity")
	}
	out, err := machine.Run(ctx, hostScript("inspect-legacy-tunnel", params), nil, nil)
	if err != nil {
		return params, err
	}
	if first, rest, _ := strings.Cut(out, "\n"); strings.HasPrefix(first, "worker=") {
		params.Worker, out = strings.TrimPrefix(first, "worker="), rest
		if err := g.verifyLegacyWorkerIdentity(ctx, j, params.Worker); err != nil {
			return params, err
		}
	}
	markerDigest, document, ok := strings.Cut(out, "\n")
	if !ok || len(markerDigest) != 64 {
		return params, errors.New("historical tunnel inspection returned no marker fingerprint")
	}
	// The document (a NodeConfig) names no key of the machine's own: the tunnel key is the one the bundle stage read
	// from the machine, behind its pinned host key, and the claim replaces the document with the declared one.
	if !json.Valid([]byte(document)) {
		return params, errors.New("historical tunnel document is not JSON")
	}
	if err := g.confirmNativeNodeAbsent(ctx, j); err != nil {
		return params, err
	}
	// Machine.Run captures complete lines and can normalize the final newline: hash the shell's representation.
	params.MarkerDigest, params.DocumentDigest = markerDigest, fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimRight(document, "\n"))))
	return params, nil
}

// verifyLegacyWorkerIdentity checks that a historical worker (its node's name, the digest of its API server and CA,
// and the server) is the join's node of the member's own cluster, or of an earlier cluster of the member's name: the
// same API server name with another CA is a cluster deleted and made again, whose worker the claim resets.
func (g *Service) verifyLegacyWorkerIdentity(ctx context.Context, j *rlark.NodeJoin, reported string) error {
	name, rest, ok := strings.Cut(reported, "/")
	digest, server, _ := strings.Cut(rest, "/")
	raw, decodeErr := hex.DecodeString(digest)
	if !ok || name != j.Spec.NodeName || decodeErr != nil || len(raw) != sha256.Size {
		return fmt.Errorf("the historical worker does not identify the requested node")
	}
	response, err := g.hooks.ProxyKubeRequest(ctx, http.MethodGet, provisionAgentID(j.Spec.ClusterID), "api/v1/namespaces/kube-public/configmaps/cluster-info", nil)
	if err != nil {
		return fmt.Errorf("verify the historical worker CA: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	var info core.ConfigMap
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&info) != nil || info.Name != "cluster-info" || info.Namespace != "kube-public" {
		return fmt.Errorf("the member API did not provide its native cluster-info")
	}
	config, err := clientcmd.Load([]byte(info.Data["kubeconfig"]))
	if err != nil || len(config.Clusters) != 1 {
		return fmt.Errorf("the member cluster-info does not identify one Kubernetes CA")
	}
	for _, cluster := range config.Clusters {
		material := append([]byte(cluster.Server+"\n"), cluster.CertificateAuthorityData...)
		if cluster.Server != "" && len(cluster.CertificateAuthorityData) > 0 && (fmt.Sprintf("%x", sha256.Sum256(material)) == digest || server == cluster.Server) {
			return nil
		}
	}
	return fmt.Errorf("the historical worker CA does not match the member cluster")
}

// confirmNativeNodeAbsent asks the member's own API whether the join's Node is gone: only a NotFound for that Node
// lets a worker be reset or a historical tunnel be taken over.
func (g *Service) confirmNativeNodeAbsent(ctx context.Context, j *rlark.NodeJoin) error {
	response, err := g.hooks.ProxyKubeRequest(ctx, http.MethodGet, provisionAgentID(j.Spec.ClusterID), "api/v1/nodes/"+j.Spec.NodeName, nil)
	if err != nil {
		return fmt.Errorf("verify historical Node absence: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusNotFound {
		return fmt.Errorf("member API did not confirm that Node %s is absent (HTTP %d)", j.Spec.NodeName, response.StatusCode)
	}
	var status metav1.Status
	if err := json.NewDecoder(response.Body).Decode(&status); err != nil || status.Reason != metav1.StatusReasonNotFound ||
		status.Details == nil || status.Details.Kind != "nodes" || status.Details.Name != j.Spec.NodeName {
		return errors.New("member API did not return a native Node NotFound status")
	}
	return nil
}
