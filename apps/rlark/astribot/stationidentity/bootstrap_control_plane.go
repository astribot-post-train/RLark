package stationidentity

import (
	"context"
	"errors"
	"net/http"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ControlPlaneNamespace holds what the control planes of new clusters handed over, a Secret each, apart from the member
// credentials Station API only reads.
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
	if b.refusesCodes(w) {
		return
	}
	var req controlPlaneRequest
	if !decodeBody(w, r, &req) {
		return
	}
	err := b.HandOver(r.Context(), req)
	var rejection *codeRejection
	switch {
	case errors.As(err, &rejection):
		b.countWrongCode()
		writeError(w, rejectionStatus(rejection), errNotForControlPlane.Reason)
	case err != nil:
		unavailable(w, "bootstrap control plane", err, "bootstrap storage unavailable")
	default:
		writeJSON(w, http.StatusOK, map[string]string{"state": "ready"})
	}
}

// HandOver stores what the machine hands over, if the code is one it redeemed for a control plane and is no node yet.
func (b *Bootstrap) HandOver(ctx context.Context, req controlPlaneRequest) error {
	admission, _, err := b.admission(ctx, req.Code)
	if err != nil {
		return err
	}
	if admission == nil || req.PublicKey == "" {
		return errUnknownCode
	}
	itsOwn := admission.Spec.PublicKey == req.PublicKey && admission.Spec.ControlPlane != nil
	if !itsOwn || admission.Status.Phase == v1alpha1.NodeAdmissionJoined {
		return errNotForControlPlane
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: ControlPlaneSecretName(admission.Spec.ClusterID)}, Data: map[string][]byte{
		ControlPlaneKubeconfig: []byte(req.Kubeconfig), ControlPlaneRegistryCA: []byte(req.RegistryCA), ControlPlaneGPUs: []byte(req.GPUs)}}
	_, err = b.ControlPlanes.Create(ctx, secret, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		_, err = b.ControlPlanes.Update(ctx, secret, metav1.UpdateOptions{})
	}
	return err
}
