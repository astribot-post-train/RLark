package stationidentity

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	typedcore "k8s.io/client-go/kubernetes/typed/core/v1"
)

var addonGVR = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "addons"}
var rlarkNodeGVR = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "nodes"}

// Bootstrap serves a machine that is not a node yet. Its only credential is
// the one-time code of a NodeAdmission: the code buys the installer, the
// machine's tunnel configuration and a short-lived token to join its cluster.
type Bootstrap struct {
	Management dynamic.Interface
	// Member returns a client of the registered cluster that may create a
	// bootstrap token in kube-system and read kube-public/cluster-info.
	Member func(ctx context.Context, clusterID string) (kubernetes.Interface, error)
	// ControlPlanes holds what the machines that became control planes of new clusters handed over, for the Gateway.
	ControlPlanes typedcore.SecretInterface
	// CA is the PEM certificate the machine verifies this API with.
	CA []byte
	// BundleFile is the installer as it lies on a machine, a tar
	// (astribot/station/bootstrap/build.sh, OUT.bundle.tar).
	BundleFile string
	// AddonsDir holds what the site's addons publish, one directory each. A
	// NodeClass's uplink.setup names a file of a built-in addon or one in it.
	AddonsDir string
	Now       func() time.Time

	mu       sync.Mutex
	failures []time.Time

	// bundleDigest is the sha256 of BundleFile as it was at bundleStamp (its size and mtime).
	digestMu     sync.Mutex
	bundleDigest string
	bundleStamp  string
}

type redeemRequest struct {
	Code      string `json:"code"`
	PublicKey string `json:"public_key"`
}

type BootstrapJoin struct {
	APIServer  string `json:"api_server"`
	Token      string `json:"token"`
	CACertHash string `json:"ca_cert_hash"`
}

type BootstrapAnswer struct {
	State         string          `json:"state"`
	Reason        string          `json:"reason,omitempty"`
	ClusterID     string          `json:"cluster_id,omitempty"`
	NodeName      string          `json:"node_name,omitempty"`
	TunnelAddress string          `json:"tunnel_address,omitempty"`
	Config        json.RawMessage `json:"config,omitempty"`
	Join          *BootstrapJoin  `json:"join,omitempty"`
	ControlPlane  *ControlPlane   `json:"control_plane,omitempty"`
	Labels        string          `json:"labels,omitempty"`
	Taints        string          `json:"taints,omitempty"`
}

func (b *Bootstrap) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	uplink := r.Method == http.MethodGet && strings.HasPrefix(path, "/b/") && strings.HasSuffix(path, "/uplink")
	codeRoute := r.Method == http.MethodPost && (path == "/v1/bootstrap/redeem" || path == "/v1/bootstrap/control-plane")
	// Every route a code opens is throttled while too many wrong codes come in.
	if (uplink || codeRoute) && b.throttled(false) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "too many wrong codes")
		return
	}
	switch {
	case uplink:
		b.uplink(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "/b/"), "/uplink"))
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/b/"):
		b.script(w, r, strings.TrimPrefix(path, "/b/"))
	case r.Method == http.MethodGet && path == "/v1/bootstrap/ca":
		// Public: an operator's command fetches it without verifying the
		// connection, compares it with the digest the command holds, and
		// verifies every connection after that with it. The CA outlives the
		// certificates it signs, so a command stays good when this API's
		// certificate is renewed.
		w.Header().Set("Content-Type", "application/x-pem-file")
		_, _ = w.Write(b.CA)
	case r.Method == http.MethodGet && path == "/v1/bootstrap/bundle":
		// The archive is hundreds of megabytes; the server's write timeout is for API calls.
		_ = http.NewResponseController(w).SetWriteDeadline(clock(b.Now).Add(30 * time.Minute))
		w.Header().Set("Content-Type", "application/x-tar")
		http.ServeFile(w, r, b.BundleFile)
	case r.Method == http.MethodGet && path == "/v1/bootstrap/bundle.sha256":
		// The first answer after the installer changes reads all of it.
		_ = http.NewResponseController(w).SetWriteDeadline(clock(b.Now).Add(30 * time.Minute))
		digest, err := b.BundleDigest()
		if err != nil {
			log.Printf("installer digest: %v", err)
			writeError(w, http.StatusServiceUnavailable, "the installer cannot be read")
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, digest+"\n")
	case r.Method == http.MethodPost && path == "/v1/bootstrap/redeem":
		b.redeem(w, r)
	case r.Method == http.MethodPost && path == "/v1/bootstrap/control-plane":
		b.controlPlane(w, r)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

// script is what the operator's one command pipes into a shell: it fetches
// the installer over a connection verified with the CA it carries and runs
// it, the same files RLark sends a machine it joins over SSH.
func (b *Bootstrap) script(w http.ResponseWriter, r *http.Request, code string) {
	if !validCode(code) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript")
	_, _ = fmt.Fprintf(w, `#!/bin/sh
# RLark node bootstrap. Unpacks the installer and runs it once. The machine
# needs curl and tar; the installer brings everything else.
set -eu
[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
B=/var/lib/rlark/bootstrap
mkdir -p $B
cat > $B/station-api-ca.crt <<'RLARK_CA'
%sRLARK_CA
want=$(curl -fsS --cacert $B/station-api-ca.crt https://%s/v1/bootstrap/bundle.sha256)
if [ "$(cat $B/bundle.sha256 2>/dev/null)" = "$want" ]; then
  echo "$(date +%%T) the installer of sha256 $want is here already"
else
  echo "$(date +%%T) loading the installer"
  bundle=$B/installer.bundle.tar
  attempt=0
  until curl -fSs -C - --cacert $B/station-api-ca.crt -o $bundle https://%s/v1/bootstrap/bundle; do
    attempt=$((attempt + 1))
    [ $attempt -lt 30 ] || { echo "the installer did not load in 30 attempts" >&2; exit 1; }
    echo "the installer's download broke off; it goes on in 10 s ($attempt/30)" >&2
    sleep 10
  done
  # A part left by an earlier installer makes another file: it goes, and the line is run again.
  echo "$want  $bundle" | sha256sum -c --status - || { rm -f $bundle; echo "the installer loaded is not of sha256 $want: run the line again" >&2; exit 1; }
  rm -f $B/bundle.sha256
  tar -xf $bundle -C $B
  echo "$want" > $B/bundle.sha256
  rm -f $bundle
fi
RLARK_SERVER=https://%s RLARK_CODE=%s RLARK_CA_FILE=$B/station-api-ca.crt exec $B/station-bootstrap
`, b.CA, r.Host, r.Host, r.Host, code)
}

// BundleDigest is the sha256 of the installer, computed again only when its file changes (it is about 2 GB).
func (b *Bootstrap) BundleDigest() (string, error) {
	b.digestMu.Lock()
	defer b.digestMu.Unlock()
	info, err := os.Stat(b.BundleFile)
	if err != nil {
		return "", err
	}
	stamp := fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
	if stamp == b.bundleStamp {
		return b.bundleDigest, nil
	}
	file, err := os.Open(b.BundleFile)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	b.bundleDigest, b.bundleStamp = hex.EncodeToString(sum.Sum(nil)), stamp
	return b.bundleDigest, nil
}

// uplink serves the device a new leaf stands behind (a robot's router): until
// that device lets the leaf out, the leaf reaches nothing, this API included,
// so the device fetches what makes it do so, with the leaf's code. The file
// is the one the machine's NodeClass declares (uplink.setup), published by an addon;
// this API does not know what is in it. The operator's command holds its
// digest and runs it only if it is that file.
func (b *Bootstrap) uplink(w http.ResponseWriter, r *http.Request, code string) {
	setup, known, err := b.UplinkSetup(r.Context(), code)
	if err != nil {
		// The reason stays here: the caller is a machine nobody knows yet.
		log.Printf("bootstrap uplink: %v", err)
		writeError(w, http.StatusServiceUnavailable, "bootstrap storage unavailable")
		return
	}
	if setup == nil {
		if !known {
			b.throttled(true)
		}
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript")
	_, _ = w.Write(setup)
}

// UplinkSetup returns the uplink setup of the class of the machine the code
// admits (NodeClass, uplink), while the code can still be redeemed: once the machine has joined
// with it, the code opens nothing. known says whether the code is one.
func (b *Bootstrap) UplinkSetup(ctx context.Context, code string) (setup []byte, known bool, err error) {
	if !validCode(code) {
		return nil, false, nil
	}
	admission, _, err := b.admission(ctx, code)
	if err != nil || admission == nil {
		return nil, false, err
	}
	name := admission.Spec.NodeClass
	if !clock(b.Now).Before(admission.Spec.ExpiresAt.Time) || admission.Spec.PublicKey != "" || name == "" {
		return nil, true, nil
	}
	object, err := b.Management.Resource(NodeClassGVR).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, true, fmt.Errorf("read NodeClass %s: %w", name, err)
	}
	uplink := typed[v1alpha1.NodeClass](object.Object).Spec.Uplink
	if uplink == nil || uplink.Setup.Addon == "" {
		return nil, true, nil
	}
	addon, path := uplink.Setup.Addon, uplink.Setup.Path
	// A built-in addon's files are this program's own; a site's addon publishes in the directory.
	if setup, builtIn, err := addons.Published(addon, path); builtIn {
		if err != nil {
			return nil, true, fmt.Errorf("read the uplink setup %s of addon %s: %w", path, addon, err)
		}
		return setup, true, nil
	}
	// Within the directory, whatever the declaration says.
	root, err := os.OpenRoot(b.AddonsDir)
	if err != nil {
		return nil, true, fmt.Errorf("open the addons directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	setup, err = root.ReadFile(filepath.Join(addon, path))
	if err != nil {
		return nil, true, fmt.Errorf("read the uplink setup %s of addon %s: %w", path, addon, err)
	}
	return setup, true, nil
}

// admission returns the NodeAdmission the code belongs to, nil if none,
// and every admission there is.
func (b *Bootstrap) admission(ctx context.Context, code string) (*v1alpha1.NodeAdmission, []v1alpha1.NodeAdmission, error) {
	digest := sha256.Sum256([]byte(code))
	hash := hex.EncodeToString(digest[:])
	list, err := b.Management.Resource(NodeAdmissionGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	all := typed[v1alpha1.NodeAdmissionList](list.UnstructuredContent()).Items
	var admission *v1alpha1.NodeAdmission
	for i := range all {
		if subtle.ConstantTimeCompare([]byte(all[i].Spec.CodeHash), []byte(hash)) == 1 {
			admission = &all[i]
		}
	}
	return admission, all, nil
}

func validCode(code string) bool {
	if len(code) < 8 || len(code) > 32 {
		return false
	}
	for _, c := range code {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// throttled keeps guessing a code slow: ten wrong codes a minute, for everyone.
func (b *Bootstrap) throttled(failed bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	cutoff := clock(b.Now).Add(-time.Minute)
	for len(b.failures) > 0 && b.failures[0].Before(cutoff) {
		b.failures = b.failures[1:]
	}
	if failed {
		b.failures = append(b.failures, clock(b.Now))
	}
	return len(b.failures) > 10
}

func (b *Bootstrap) redeem(w http.ResponseWriter, r *http.Request) {
	var req redeemRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if key, err := base64.StdEncoding.DecodeString(req.PublicKey); err != nil || len(key) != 32 || !validCode(req.Code) {
		writeError(w, http.StatusBadRequest, "code and a WireGuard public_key are required")
		return
	}
	answer, status, err := b.Redeem(r.Context(), req.Code, req.PublicKey)
	if err != nil {
		log.Printf("bootstrap redeem: %v", err)
		// What the machine's cluster refuses is said as it is: an administrator
		// fixes it and the machine runs its command again.
		var refusal *RedeemRefusal
		if errors.As(err, &refusal) {
			writeError(w, http.StatusServiceUnavailable, refusal.Reason)
			return
		}
		writeError(w, http.StatusServiceUnavailable, "bootstrap storage unavailable")
		return
	}
	if status == http.StatusNotFound {
		b.throttled(true)
	}
	writeJSON(w, status, answer)
}

// ControlPlaneNamespace holds those Secrets, apart from the member credentials Station API only reads.
const ControlPlaneNamespace = "station-control-planes"

// ControlPlaneSecretName is the Secret that holds what the machine that became the control plane of a cluster handed over.
func ControlPlaneSecretName(clusterID string) string { return "control-plane-" + clusterID }

// The keys of that Secret: the administrator's kubeconfig, the CA of the registry the machine's installer trusts, and
// the models of its GPUs, a line each.
const (
	ControlPlaneKubeconfig = "admin.conf"
	ControlPlaneRegistryCA = "registry-ca.crt"
	ControlPlaneGPUs       = "gpus"
)

type controlPlaneRequest struct {
	Code       string `json:"code"`
	PublicKey  string `json:"public_key"`
	Kubeconfig string `json:"kubeconfig"`
	RegistryCA string `json:"registry_ca"`
	GPUs       string `json:"gpus"`
}

// controlPlane takes the administrator's credential of the cluster a machine has just become the control plane of,
// from the machine that redeemed the code for it: the Gateway installs RLark's part with it and deletes it.
func (b *Bootstrap) controlPlane(w http.ResponseWriter, r *http.Request) {
	var req controlPlaneRequest
	if !decodeBody(w, r, &req) {
		return
	}
	status, err := b.HandOver(r.Context(), req)
	if err != nil {
		log.Printf("bootstrap control plane: %v", err)
		writeError(w, http.StatusServiceUnavailable, "bootstrap storage unavailable")
		return
	}
	if status != http.StatusOK {
		b.throttled(true)
		writeError(w, status, "the code is not this machine's for a control plane")
		return
	}
	writeJSON(w, status, map[string]string{"state": "ready"})
}

// HandOver stores what the machine hands over, if the code is one it redeemed for a control plane and is no node yet.
func (b *Bootstrap) HandOver(ctx context.Context, req controlPlaneRequest) (int, error) {
	admission, _, err := b.admission(ctx, req.Code)
	if err != nil {
		return 0, err
	}
	if admission == nil || req.PublicKey == "" {
		return http.StatusNotFound, nil
	}
	if admission.Spec.PublicKey != req.PublicKey || admission.Spec.ControlPlane == nil || admission.Status.Phase == v1alpha1.NodeAdmissionJoined {
		return http.StatusConflict, nil
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: ControlPlaneSecretName(admission.Spec.ClusterID)}, Data: map[string][]byte{
		ControlPlaneKubeconfig: []byte(req.Kubeconfig), ControlPlaneRegistryCA: []byte(req.RegistryCA), ControlPlaneGPUs: []byte(req.GPUs)}}
	_, err = b.ControlPlanes.Create(ctx, secret, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		_, err = b.ControlPlanes.Update(ctx, secret, metav1.UpdateOptions{})
	}
	return http.StatusOK, err
}
