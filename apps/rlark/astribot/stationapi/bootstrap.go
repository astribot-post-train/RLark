package stationapi

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	typedcore "k8s.io/client-go/kubernetes/typed/core/v1"
)

// Bootstrap serves a machine that is not a node yet. Its only credential is the one-time code of a NodeAdmission: the
// code buys the installer, the machine's tunnel configuration and a short-lived token to join its cluster.
type Bootstrap struct {
	Management dynamic.Interface
	// Member returns a client of the registered cluster that may create a bootstrap token in kube-system and read
	// kube-public/cluster-info.
	Member func(ctx context.Context, clusterID string) (kubernetes.Interface, error)
	// ControlPlanes holds what the machines that became control planes of new clusters handed over, for the Gateway.
	ControlPlanes typedcore.SecretInterface
	// CA is the PEM certificate the machine verifies this API with.
	CA []byte
	// BundleFile is the installer as it lies on a machine, a tar (astribot/station/bootstrap/build.sh, OUT.bundle.tar).
	BundleFile string
	// AddonsDir holds what the site's addons publish, one directory each. A NodeClass's uplink.setup names a file of a
	// built-in addon or one in it.
	AddonsDir string
	Now       func() time.Time

	mu       sync.Mutex
	failures []time.Time

	// bundleDigest is the sha256 of BundleFile as it was at bundleStamp (its size and mtime).
	digestMu     sync.Mutex
	bundleDigest string
	bundleStamp  string
}

// Handler answers the routes a machine that is not a node yet uses: /b/<code> and /v1/bootstrap/.
func (b *Bootstrap) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /b/{code}", b.script)
	mux.HandleFunc("GET /b/{code}/uplink", b.uplink)
	mux.HandleFunc("GET /v1/bootstrap/ca", b.serveCA)
	mux.HandleFunc("GET /v1/bootstrap/bundle", b.bundle)
	mux.HandleFunc("GET /v1/bootstrap/bundle.sha256", b.serveBundleDigest)
	mux.HandleFunc("POST /v1/bootstrap/redeem", b.redeem)
	mux.HandleFunc("POST /v1/bootstrap/control-plane", b.controlPlane)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusNotFound, "not found")
	})
	return mux
}

// refusesCodes answers a request with a code while too many wrong ones come in, which keeps guessing one slow: ten
// wrong codes a minute, for everyone. Every route a code opens asks it first.
func (b *Bootstrap) refusesCodes(w http.ResponseWriter, r *http.Request) bool {
	b.mu.Lock()
	cutoff := b.Now().Add(-time.Minute)
	b.failures = slices.DeleteFunc(b.failures, func(at time.Time) bool { return at.Before(cutoff) })
	refused := len(b.failures) > 10
	b.mu.Unlock()
	if refused {
		w.Header().Set("Retry-After", "60")
		writeError(w, r, http.StatusTooManyRequests, "too many wrong codes")
	}
	return refused
}

// countWrongCode counts a code that is none, or not the caller's.
func (b *Bootstrap) countWrongCode() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = append(b.failures, b.Now())
}

// uplink serves the device a new leaf stands behind (a robot's router) what makes it let the leaf out, for the leaf's
// code: until then the leaf reaches nothing, this API included. The file is the one the machine's NodeClass declares
// (uplink.setup); the operator's command holds its digest and runs no other.
func (b *Bootstrap) uplink(w http.ResponseWriter, r *http.Request) {
	if b.refusesCodes(w, r) {
		return
	}
	setup, known, err := b.UplinkSetup(r.Context(), r.PathValue("code"))
	if err != nil {
		// The reason stays here: the caller is a machine nobody knows yet.
		unavailable(w, r, "bootstrap uplink", err, "bootstrap storage unavailable")
		return
	}
	if setup == nil {
		if !known {
			b.countWrongCode()
		}
		writeError(w, r, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript")
	_, _ = w.Write(setup)
}

// UplinkSetup returns the uplink setup of the class of the machine the code admits (NodeClass, uplink), while the code
// can still be redeemed: once the machine has joined with it, the code opens nothing. known says whether the code is one.
func (b *Bootstrap) UplinkSetup(ctx context.Context, code string) (setup []byte, known bool, err error) {
	if !validCode(code) {
		return nil, false, nil
	}
	admission, _, err := b.admission(ctx, code)
	if err != nil || admission == nil {
		return nil, false, err
	}
	name := admission.Spec.NodeClass
	if !b.Now().Before(admission.Spec.ExpiresAt.Time) || admission.Spec.PublicKey != "" || name == "" {
		return nil, true, nil
	}
	class, err := typedobject.Get[v1alpha1.NodeClass](ctx, b.Management.Resource(stationidentity.NodeClassGVR), name)
	if err != nil {
		return nil, true, fmt.Errorf("read NodeClass %s: %w", name, err)
	}
	uplink := class.Spec.Uplink
	if uplink == nil {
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

// admission returns the NodeAdmission the code belongs to, nil if none, and every admission there is.
func (b *Bootstrap) admission(ctx context.Context, code string) (*v1alpha1.NodeAdmission, []v1alpha1.NodeAdmission, error) {
	hash := digest.Hex([]byte(code))
	all, err := typedobject.List[v1alpha1.NodeAdmission](ctx, b.Management.Resource(stationidentity.NodeAdmissionGVR), metav1.ListOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("list NodeAdmissions: %w", err)
	}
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
	if b.refusesCodes(w, r) {
		return
	}
	var req nodeapi.RedeemRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if _, valid := stationidentity.WireguardKey(req.PublicKey); !valid || !validCode(req.Code) {
		writeError(w, r, http.StatusBadRequest, "code and a WireGuard public_key are required")
		return
	}
	answer, err := b.Redeem(r.Context(), req.Code, req.PublicKey)
	var rejection *codeRejection
	var refusal *clusterRefusal
	switch {
	case errors.As(err, &rejection):
		if rejection == errUnknownCode {
			b.countWrongCode()
		}
		httpjson.Write(w, rejectionStatus(rejection), nodeapi.RedeemAnswer{State: nodeapi.RedeemRejected, Reason: rejection.Reason})
	case errors.As(err, &refusal):
		// What the machine's cluster refuses is said as it is: an administrator fixes it and the machine runs its
		// command again.
		unavailable(w, r, "bootstrap redeem", err, refusal.Reason)
	case err != nil:
		unavailable(w, r, "bootstrap redeem", err, "bootstrap storage unavailable")
	case answer.State == nodeapi.RedeemPending:
		httpjson.Write(w, http.StatusAccepted, answer)
	default:
		httpjson.Write(w, http.StatusOK, answer)
	}
}
