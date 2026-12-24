package stationidentity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
)

// NetworkEnrollmentRequest is what a node reports to join the site network.
// The private key never leaves the node; the public key is not a credential:
// the request is bound to the node by its verified Pod token.
type NetworkEnrollmentRequest struct {
	PublicKey      string
	Addresses      []string
	ObservedSource string
}

// NetworkEnrollmentAnswer is the controller's current answer. Config is the
// exact document station-gateway reconciles (a Hub's with its relay token) and
// ConfigHash its SHA-256.
type NetworkEnrollmentAnswer struct {
	State         string          `json:"state"`
	Reason        string          `json:"reason,omitempty"`
	Address       string          `json:"address,omitempty"`
	TunnelAddress string          `json:"tunnel_address,omitempty"`
	Config        json.RawMessage `json:"config,omitempty"`
	ConfigHash    string          `json:"config_hash,omitempty"`
}

type NetworkEnroller interface {
	Enroll(context.Context, Evidence, NetworkEnrollmentRequest) (NetworkEnrollmentAnswer, error)
}

type enrollmentRequest struct {
	ClusterID string   `json:"cluster_id"`
	PublicKey string   `json:"public_key"`
	Addresses []string `json:"addresses"`
}

func (r enrollmentRequest) validate() error {
	if _, valid := wireguardKey(r.PublicKey); !valid {
		return errors.New("public_key must be a WireGuard public key")
	}
	if len(r.Addresses) > 8 {
		return errors.New("too many addresses")
	}
	for _, address := range r.Addresses {
		if !isIPv4(address) {
			return errors.New("addresses must be IPv4 addresses")
		}
	}
	return nil
}

func (a *API) enroll(w http.ResponseWriter, r *http.Request, token string) {
	var req enrollmentRequest
	if !decodeBody(w, r, &req) {
		return
	}
	e, err := a.authenticate(r.Context(), req.ClusterID, token)
	if err != nil {
		writeAuthError(w, req.ClusterID, err)
		return
	}
	if err := req.validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.EnrollmentLimiter.Allow(e, clock(a.Now)) {
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, "enrollment rate limit exceeded")
		return
	}
	source, _, _ := net.SplitHostPort(r.RemoteAddr)
	answer, err := a.Enrollments.Enroll(r.Context(), e, NetworkEnrollmentRequest{
		PublicKey: req.PublicKey, Addresses: req.Addresses, ObservedSource: source,
	})
	if errors.Is(err, ErrNodeNotRecorded) {
		// The node's report makes or passes its record; the agent retries.
		writeError(w, http.StatusConflict, "pending: the node record is not of this Node yet")
		return
	}
	if err != nil {
		unavailable(w, "network enrollment of "+req.ClusterID+"/"+e.NodeName, err, "network enrollment storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

// ErrNodeNotRecorded says the node's NetworkEnrollment is not there yet (its
// first report creates it), is of another Node UID, or is of a removed node.
var ErrNodeNotRecorded = errors.New("the node record is not of this Node")

// KubernetesNetworkEnroller writes the node's key and addresses into its
// NetworkEnrollment and returns the status station-controller wrote for
// exactly that request, a Hub's document with its site's relay token. Whose the record is, is not its to change.
type KubernetesNetworkEnroller struct {
	Client     dynamic.Interface
	Namespaces ObservationNamespaceResolver
}

func (s *KubernetesNetworkEnroller) Enroll(ctx context.Context, evidence Evidence, request NetworkEnrollmentRequest) (NetworkEnrollmentAnswer, error) {
	namespace, err := s.Namespaces.ResolveObservationNamespace(ctx, evidence.ClusterID)
	if err != nil {
		return NetworkEnrollmentAnswer{}, fmt.Errorf("resolve enrollment namespace: %w", err)
	}
	resource := s.Client.Resource(NetworkEnrollmentGVR).Namespace(namespace)
	object, err := resource.Get(ctx, evidence.NodeName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return NetworkEnrollmentAnswer{}, ErrNodeNotRecorded
	}
	if err != nil {
		return NetworkEnrollmentAnswer{}, fmt.Errorf("read NetworkEnrollment: %w", err)
	}
	enrollment := typed[v1alpha1.NetworkEnrollment](object.Object)
	spec, status := &enrollment.Spec, enrollment.Status
	if spec.Retired || spec.NodeUID != evidence.NodeUID {
		return NetworkEnrollmentAnswer{}, ErrNodeNotRecorded
	}
	pending := NetworkEnrollmentAnswer{State: "pending", Reason: "waiting for station-controller"}
	recorded := spec.PublicKey == request.PublicKey && spec.ObservedSource == request.ObservedSource &&
		slices.Equal(spec.Addresses, request.Addresses)
	if !recorded {
		// The resourceVersion makes a concurrent writer lose instead of
		// silently replacing a newer report.
		spec.PublicKey, spec.ObservedSource, spec.Addresses = request.PublicKey, request.ObservedSource, request.Addresses
		if _, err := resource.Update(ctx, untyped(enrollment), metav1.UpdateOptions{}); err != nil && !apierrors.IsConflict(err) {
			return NetworkEnrollmentAnswer{}, fmt.Errorf("update NetworkEnrollment: %w", err)
		}
		return pending, nil
	}
	if status.ObservedGeneration != enrollment.Generation || status.PublicKey != request.PublicKey {
		return pending, nil
	}
	return s.answer(ctx, enrollment)
}

// answer is what station-controller's status says of the request the enrollment holds.
func (s *KubernetesNetworkEnroller) answer(ctx context.Context, enrollment *v1alpha1.NetworkEnrollment) (NetworkEnrollmentAnswer, error) {
	status := enrollment.Status
	answer := NetworkEnrollmentAnswer{Reason: status.Reason, Address: status.Address, TunnelAddress: status.TunnelAddress}
	switch status.Phase {
	case v1alpha1.NetworkEnrollmentEnrolled:
		answer.State = "enrolled"
		if status.Config != "" {
			config, hash, err := documentWithRelayToken(ctx, s.Client, enrolledHolder(enrollment))
			if err != nil {
				return NetworkEnrollmentAnswer{}, err
			}
			answer.Config, answer.ConfigHash = json.RawMessage(config), hash
		}
	case v1alpha1.NetworkEnrollmentRejected:
		answer.State = "rejected"
	default:
		answer.State = "pending"
	}
	return answer, nil
}
