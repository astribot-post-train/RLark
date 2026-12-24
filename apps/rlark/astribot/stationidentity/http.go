// Package stationidentity is Station API (cmd/station-api) and the station agent that reports to it
// (cmd/station-agent).
package stationidentity

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

var (
	ErrClusterNotRegistered = errors.New("cluster is not registered")
	ErrIdentityUnavailable  = errors.New("identity verification unavailable")
	ErrIdentityDenied       = errors.New("identity denied")
)

// IdentityReader resolves fresh, server-side evidence from a registered cluster.
type IdentityReader interface {
	Authenticate(context.Context, string) (Evidence, error)
	// CurrentNodeUID is the UID of the Node of the name now: a historical heartbeat is not proof that it still exists.
	CurrentNodeUID(context.Context, string) (string, error)
}

// ClusterRegistry resolves a caller-supplied routing hint only to a trusted,
// server-owned registration. Implementations must not fetch arbitrary URLs.
type ClusterRegistry interface {
	Reader(context.Context, string) (IdentityReader, error)
}

type ObservationSink interface {
	Store(context.Context, Evidence, Observation) error
}

type API struct {
	Registry           ClusterRegistry
	Observations       ObservationSink
	ObservationLimiter *NodeLimiter
	Ready              func(context.Context) error
	Now                func() time.Time
	Enrollments        NetworkEnroller
	EnrollmentLimiter  *NodeLimiter
	// Bootstrap admits machines that are not nodes yet by a one-time code.
	Bootstrap *Bootstrap
	// Documents gives a node its document for its WireGuard key.
	Documents *NetworkDocuments
	// GatewayCredentialFile holds what the Gateway reads NetworkSummary with.
	GatewayCredentialFile string
	NetworkSummary        *NodeNetworkSummaryReader
}

type observationRequest struct {
	ClusterID   string      `json:"cluster_id"`
	Observation Observation `json:"observation"`
}

func (a *API) ServeHTTP(response http.ResponseWriter, r *http.Request) {
	w := refusal{ResponseWriter: response, request: r}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch route := r.Method + " " + r.URL.Path; {
	case route == "GET /healthz":
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case route == "GET /readyz":
		if a.Ready(r.Context()) != nil {
			writeError(w, http.StatusServiceUnavailable, "station API dependencies are unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	case strings.HasPrefix(r.URL.Path, "/b/") || strings.HasPrefix(r.URL.Path, "/v1/bootstrap/"):
		a.Bootstrap.ServeHTTP(w, r)
	// For the node's WireGuard key, with no token: its own document, its link record, how far a new node's key has
	// reached its peers, and what a hub found on its site's network.
	case route == "POST /v1/network/document":
		a.Documents.ServeHTTP(w, r)
	case route == "POST /v1/network/link":
		a.Documents.ServeLink(w, r)
	case route == "POST /v1/network/propagation":
		a.Documents.ServePropagation(w, r)
	case route == "POST /v1/network/discovery-scan":
		a.Documents.ServeDiscoveryScan(w, r)
	case route == "POST /v1/network/discovered":
		a.Documents.ServeDiscovered(w, r)
	case r.Method != http.MethodPost:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	default:
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch {
		case token == "":
			writeError(w, http.StatusUnauthorized, "bearer token required")
		case r.URL.Path == "/v1/internal/node-network":
			a.nodeNetwork(w, r, token)
		case r.URL.Path == "/v1/observations":
			a.observe(w, r, token)
		case r.URL.Path == "/v1/network/enrollments":
			a.enroll(w, r, token)
		default:
			writeError(w, http.StatusNotFound, "not found")
		}
	}
}

func (a *API) nodeNetwork(w http.ResponseWriter, r *http.Request, token string) {
	credential, err := readGatewayCredential(a.GatewayCredentialFile)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "network summary credential is unavailable")
		return
	}
	expected := sha256.Sum256([]byte(credential))
	provided := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(expected[:], provided[:]) != 1 {
		writeError(w, http.StatusUnauthorized, "invalid service credential")
		return
	}
	var request struct {
		ClusterID string `json:"cluster_id"`
		NodeName  string `json:"node_name"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	if request.ClusterID == "" || len(request.ClusterID) > 128 || request.NodeName == "" || len(request.NodeName) > 253 {
		writeError(w, http.StatusBadRequest, "cluster_id and node_name are required")
		return
	}
	summary, err := a.NetworkSummary.Read(r.Context(), request.ClusterID, request.NodeName)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "network summary is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

// identified authenticates the caller of the cluster it names by its token; if it cannot, it has answered the request.
func (a *API) identified(w http.ResponseWriter, r *http.Request, clusterID, token string) (evidence Evidence, ok bool) {
	evidence, err := a.authenticate(r.Context(), clusterID, token)
	if err == nil {
		return evidence, true
	}
	log.Printf("identity for cluster %q: %v", clusterID, err)
	if errors.Is(err, ErrIdentityUnavailable) {
		writeError(w, http.StatusServiceUnavailable, "identity verification unavailable")
	} else {
		writeError(w, http.StatusUnauthorized, "identity rejected")
	}
	return Evidence{}, false
}

// withinRate counts a request of the node for what against its limit; if it is over, it has answered the request.
func (a *API) withinRate(w http.ResponseWriter, limiter *NodeLimiter, evidence Evidence, what string) bool {
	if limiter.Allow(evidence, a.Now()) {
		return true
	}
	w.Header().Set("Retry-After", "1")
	writeError(w, http.StatusTooManyRequests, what+" rate limit exceeded")
	return false
}

// authenticate returns ErrIdentityUnavailable when the identity could not be read; any other error denies it.
func (a *API) authenticate(ctx context.Context, clusterID, token string) (Evidence, error) {
	if clusterID == "" {
		return Evidence{}, ErrIdentityDenied
	}
	reader, err := a.Registry.Reader(ctx, clusterID)
	if err != nil {
		if errors.Is(err, ErrClusterNotRegistered) {
			return Evidence{}, err
		}
		return Evidence{}, fmt.Errorf("%w: %w", ErrIdentityUnavailable, err)
	}
	return reader.Authenticate(ctx, token)
}

func (a *API) observe(w http.ResponseWriter, r *http.Request, token string) {
	var req observationRequest
	if !decodeBody(w, r, &req) {
		return
	}
	e, ok := a.identified(w, r, req.ClusterID, token)
	if !ok {
		return
	}
	if err := validateObservation(req.Observation, a.Now()); err != nil {
		log.Printf("observation of %s/%s rejected: %v", req.ClusterID, e.NodeName, err)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.withinRate(w, a.ObservationLimiter, e, "observation") {
		return
	}
	if err := a.Observations.Store(r.Context(), e, req.Observation); err != nil {
		unavailable(w, "observation of "+req.ClusterID+"/"+e.NodeName, err, "observation storage unavailable")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "node_uid": e.NodeUID, "reported_at": a.Now().UTC()})
}
