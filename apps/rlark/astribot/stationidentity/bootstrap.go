package stationidentity

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	typedcore "k8s.io/client-go/kubernetes/typed/core/v1"
)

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

// BootstrapControlPlane is v1alpha1.NodeAdmissionControlPlane as the installer reads it.
type BootstrapControlPlane struct {
	Name          string `json:"name"`
	PodSubnet     string `json:"pod_subnet"`
	ServiceSubnet string `json:"service_subnet"`
}

type BootstrapAnswer struct {
	State         string                 `json:"state"`
	Reason        string                 `json:"reason,omitempty"`
	ClusterID     string                 `json:"cluster_id,omitempty"`
	NodeName      string                 `json:"node_name,omitempty"`
	TunnelAddress string                 `json:"tunnel_address,omitempty"`
	Config        json.RawMessage        `json:"config,omitempty"`
	Join          *BootstrapJoin         `json:"join,omitempty"`
	ControlPlane  *BootstrapControlPlane `json:"control_plane,omitempty"`
	Labels        string                 `json:"labels,omitempty"`
	Taints        string                 `json:"taints,omitempty"`
}

func (b *Bootstrap) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch route := r.Method + " " + path; {
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/b/"):
		if script, uplink := strings.CutSuffix(path, "/uplink"); uplink {
			b.uplink(w, r, strings.TrimPrefix(script, "/b/"))
		} else {
			b.script(w, r, strings.TrimPrefix(path, "/b/"))
		}
	case route == "GET /v1/bootstrap/ca":
		// Public: an operator's command fetches it without verifying the
		// connection, compares it with the digest the command holds, and
		// verifies every connection after that with it. The CA outlives the
		// certificates it signs, so a command stays good when this API's
		// certificate is renewed.
		w.Header().Set("Content-Type", "application/x-pem-file")
		_, _ = w.Write(b.CA)
	case route == "GET /v1/bootstrap/bundle":
		b.bundle(w, r)
	case route == "GET /v1/bootstrap/bundle.sha256":
		b.serveBundleDigest(w)
	case route == "POST /v1/bootstrap/redeem":
		b.redeem(w, r)
	case route == "POST /v1/bootstrap/control-plane":
		b.controlPlane(w, r)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

// refusesCodes answers a request with a code while too many wrong ones come in, which keeps guessing one slow: ten
// wrong codes a minute, for everyone. Every route a code opens asks it first.
func (b *Bootstrap) refusesCodes(w http.ResponseWriter) bool {
	b.mu.Lock()
	cutoff := clock(b.Now).Add(-time.Minute)
	b.failures = slices.DeleteFunc(b.failures, func(at time.Time) bool { return at.Before(cutoff) })
	refused := len(b.failures) > 10
	b.mu.Unlock()
	if refused {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "too many wrong codes")
	}
	return refused
}

// countWrongCode counts a code that is none, or not the caller's.
func (b *Bootstrap) countWrongCode() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = append(b.failures, clock(b.Now))
}

// uplink serves the device a new leaf stands behind (a robot's router): until
// that device lets the leaf out, the leaf reaches nothing, this API included,
// so the device fetches what makes it do so, with the leaf's code. The file
// is the one the machine's NodeClass declares (uplink.setup), published by an addon;
// this API does not know what is in it. The operator's command holds its
// digest and runs it only if it is that file.
func (b *Bootstrap) uplink(w http.ResponseWriter, r *http.Request, code string) {
	if b.refusesCodes(w) {
		return
	}
	setup, known, err := b.UplinkSetup(r.Context(), code)
	if err != nil {
		// The reason stays here: the caller is a machine nobody knows yet.
		unavailable(w, "bootstrap uplink", err, "bootstrap storage unavailable")
		return
	}
	if setup == nil {
		if !known {
			b.countWrongCode()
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
	setup, err = b.addonFile(uplink.Setup.Addon, uplink.Setup.Path)
	if err != nil {
		return nil, true, fmt.Errorf("read the uplink setup %s of addon %s: %w", uplink.Setup.Path, uplink.Setup.Addon, err)
	}
	return setup, true, nil
}

// addonFile is a file an addon publishes: a built-in addon's is this program's own, a site's addon's is in AddonsDir.
func (b *Bootstrap) addonFile(addon, path string) ([]byte, error) {
	if content, builtIn, err := addons.Published(addon, path); builtIn {
		return content, err
	}
	// Within the directory, whatever the declaration says.
	root, err := os.OpenRoot(b.AddonsDir)
	if err != nil {
		return nil, fmt.Errorf("open the addons directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(filepath.Join(addon, path))
}

// admission returns the NodeAdmission the code belongs to, nil if none,
// and every admission there is.
func (b *Bootstrap) admission(ctx context.Context, code string) (*v1alpha1.NodeAdmission, []v1alpha1.NodeAdmission, error) {
	hash := hexDigest([]byte(code))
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

func (b *Bootstrap) redeem(w http.ResponseWriter, r *http.Request) {
	if b.refusesCodes(w) {
		return
	}
	var req redeemRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if _, valid := wireguardKey(req.PublicKey); !valid || !validCode(req.Code) {
		writeError(w, http.StatusBadRequest, "code and a WireGuard public_key are required")
		return
	}
	answer, err := b.Redeem(r.Context(), req.Code, req.PublicKey)
	var rejection *codeRejection
	var refusal *RedeemRefusal
	switch {
	case errors.As(err, &rejection):
		if rejection == errUnknownCode {
			b.countWrongCode()
		}
		writeJSON(w, rejectionStatus(rejection), BootstrapAnswer{State: "rejected", Reason: rejection.Reason})
	case errors.As(err, &refusal):
		// What the machine's cluster refuses is said as it is: an administrator
		// fixes it and the machine runs its command again.
		unavailable(w, "bootstrap redeem", err, refusal.Reason)
	case err != nil:
		unavailable(w, "bootstrap redeem", err, "bootstrap storage unavailable")
	case answer.State == "pending":
		writeJSON(w, http.StatusAccepted, answer)
	default:
		writeJSON(w, http.StatusOK, answer)
	}
}
