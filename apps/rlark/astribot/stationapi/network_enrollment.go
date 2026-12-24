package stationapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"
)

// NetworkEnroller enrolls the WireGuard keys of nodes.
type NetworkEnroller interface {
	// Enroll takes the request of the node of evidence, which came from the address observedSource.
	Enroll(ctx context.Context, evidence stationidentity.Evidence, request stationidentity.NetworkEnrollmentRequest, observedSource string) (stationidentity.NetworkEnrollmentAnswer, error)
}

func (a *API) enroll(w http.ResponseWriter, r *http.Request, token string) {
	var req stationidentity.NetworkEnrollmentRequest
	if !decodeBody(w, r, &req) {
		return
	}
	e, ok := a.identified(w, r, req.ClusterID, token)
	if !ok {
		return
	}
	if err := req.Validate(); err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if !a.withinRate(w, r, a.EnrollmentLimiter, e, "enrollment") {
		return
	}
	source, _, _ := net.SplitHostPort(r.RemoteAddr)
	answer, err := a.Enrollments.Enroll(r.Context(), e, req, source)
	if errors.Is(err, ErrNodeNotRecorded) {
		// The node's report makes or passes its record; the agent retries.
		writeError(w, r, http.StatusConflict, "pending: the node record is not of this Node yet")
		return
	}
	if err != nil {
		unavailable(w, r, "network enrollment of "+req.ClusterID+"/"+e.NodeName, err, "network enrollment storage unavailable")
		return
	}
	httpjson.Write(w, http.StatusOK, answer)
}

// ErrNodeNotRecorded says the node's NetworkEnrollment is not there yet (its first report creates it), is of another Node
// UID, or is of a removed node.
var ErrNodeNotRecorded = errors.New("the node record is not of this Node")

// KubernetesNetworkEnroller writes the node's key and addresses into its NetworkEnrollment and returns the status
// station-controller wrote for exactly that request. Whose the record is, is not its to change.
type KubernetesNetworkEnroller struct {
	Client     dynamic.Interface
	Namespaces ObservationNamespaceResolver
}

func (s *KubernetesNetworkEnroller) Enroll(
	ctx context.Context, evidence stationidentity.Evidence, request stationidentity.NetworkEnrollmentRequest, observedSource string,
) (stationidentity.NetworkEnrollmentAnswer, error) {
	namespace, err := s.Namespaces.ResolveObservationNamespace(ctx, evidence.ClusterID)
	if err != nil {
		return stationidentity.NetworkEnrollmentAnswer{}, fmt.Errorf("resolve enrollment namespace: %w", err)
	}
	resource := s.Client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	enrollment, err := typedobject.Get[v1alpha1.NetworkEnrollment](ctx, resource, evidence.NodeName)
	if apierrors.IsNotFound(err) {
		return stationidentity.NetworkEnrollmentAnswer{}, ErrNodeNotRecorded
	}
	if err != nil {
		return stationidentity.NetworkEnrollmentAnswer{}, fmt.Errorf("read NetworkEnrollment: %w", err)
	}
	spec, status := &enrollment.Spec, enrollment.Status
	if spec.Retired || spec.NodeUID != evidence.NodeUID {
		return stationidentity.NetworkEnrollmentAnswer{}, ErrNodeNotRecorded
	}
	pending := stationidentity.NetworkEnrollmentAnswer{State: stationidentity.EnrollmentPending, Reason: "waiting for station-controller"}
	recorded := spec.PublicKey == request.PublicKey && spec.ObservedSource == observedSource &&
		slices.Equal(spec.Addresses, request.Addresses)
	if !recorded {
		// A concurrent writer loses instead of silently replacing a newer report.
		spec.PublicKey, spec.ObservedSource, spec.Addresses = request.PublicKey, observedSource, request.Addresses
		if _, err := typedobject.Update(ctx, resource, &enrollment); err != nil && !apierrors.IsConflict(err) {
			return stationidentity.NetworkEnrollmentAnswer{}, fmt.Errorf("update NetworkEnrollment: %w", err)
		}
		return pending, nil
	}
	if status.ObservedGeneration != enrollment.Generation || status.PublicKey != request.PublicKey {
		return pending, nil
	}
	return s.answer(ctx, &enrollment)
}

// answer is what station-controller's status says of the request the enrollment holds.
func (s *KubernetesNetworkEnroller) answer(ctx context.Context, enrollment *v1alpha1.NetworkEnrollment) (stationidentity.NetworkEnrollmentAnswer, error) {
	status := enrollment.Status
	answer := stationidentity.NetworkEnrollmentAnswer{Reason: status.Reason, Address: status.Address, TunnelAddress: status.TunnelAddress}
	switch status.Phase {
	case v1alpha1.NetworkEnrollmentEnrolled:
		answer.State = stationidentity.EnrollmentEnrolled
		config, hash, err := documentWithRelayToken(ctx, s.Client, stationidentity.EnrolledHolder(enrollment))
		if err != nil {
			return stationidentity.NetworkEnrollmentAnswer{}, err
		}
		answer.Config, answer.ConfigHash = json.RawMessage(config), hash
	case v1alpha1.NetworkEnrollmentRejected:
		answer.State = stationidentity.EnrollmentRejected
	default:
		answer.State = stationidentity.EnrollmentPending
	}
	return answer, nil
}
