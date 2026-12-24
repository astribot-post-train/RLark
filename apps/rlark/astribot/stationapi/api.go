// Package stationapi is Station API (cmd/station-api): it takes the reports of the nodes, gives each its network
// configuration and serves the machines that join by a code.
package stationapi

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

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationclient"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

// ClusterRegistry resolves the cluster a caller names only to a trusted registration of this server's, never to an
// address of the caller's.
type ClusterRegistry interface {
	Reader(context.Context, string) (stationidentity.IdentityReader, error)
}

// ObservationSink keeps the validated report of a node.
type ObservationSink interface {
	Store(context.Context, stationidentity.Evidence, stationidentity.Observation) error
}

// API is what the routes of Station API answer from.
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

// Handler answers the machine-facing API: a machine's code, a node's WireGuard key or a bearer token opens a route.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpjson.Write(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", a.readiness)
	bootstrap := a.Bootstrap.Handler()
	mux.Handle("/b/", bootstrap)
	mux.Handle("/v1/bootstrap/", bootstrap)
	// For the node's WireGuard key, with no token: its own document, its link record, how far a new node's key has
	// reached its peers, and what a hub found on its site's network.
	mux.HandleFunc("POST /v1/network/document", a.Documents.ServeDocument)
	mux.HandleFunc("POST /v1/network/link", a.Documents.ServeLink)
	mux.HandleFunc("POST /v1/network/propagation", a.Documents.ServePropagation)
	mux.HandleFunc("POST /v1/network/discovery-scan", a.Documents.ServeDiscoveryScan)
	mux.HandleFunc("POST /v1/network/discovered", a.Documents.ServeDiscovered)
	mux.HandleFunc("POST /v1/internal/node-network", withToken(a.nodeNetwork))
	mux.HandleFunc("POST /v1/observations", withToken(a.observe))
	mux.HandleFunc("POST /v1/network/enrollments", withToken(a.enroll))
	noRoute := withToken(func(w http.ResponseWriter, r *http.Request, _ string) {
		writeError(w, r, http.StatusNotFound, "not found")
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, r, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		noRoute(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

// withToken gives answer the bearer token of the request, and refuses a request without one.
func withToken(answer func(w http.ResponseWriter, r *http.Request, token string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" {
			writeError(w, r, http.StatusUnauthorized, "bearer token required")
			return
		}
		answer(w, r, token)
	}
}

func (a *API) readiness(w http.ResponseWriter, r *http.Request) {
	if a.Ready(r.Context()) != nil {
		writeError(w, r, http.StatusServiceUnavailable, "station API dependencies are unavailable")
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (a *API) nodeNetwork(w http.ResponseWriter, r *http.Request, token string) {
	credential, err := stationclient.ReadGatewayCredential(a.GatewayCredentialFile)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "network summary credential is unavailable")
		return
	}
	expected := sha256.Sum256([]byte(credential))
	provided := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(expected[:], provided[:]) != 1 {
		writeError(w, r, http.StatusUnauthorized, "invalid service credential")
		return
	}
	var request stationidentity.NodeNetworkRequest
	if !decodeBody(w, r, &request) {
		return
	}
	if request.ClusterID == "" || len(request.ClusterID) > 128 || request.NodeName == "" || len(request.NodeName) > 253 {
		writeError(w, r, http.StatusBadRequest, "cluster_id and node_name are required")
		return
	}
	summary, err := a.NetworkSummary.Read(r.Context(), request.ClusterID, request.NodeName)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "network summary is unavailable")
		return
	}
	httpjson.Write(w, http.StatusOK, summary)
}

// identified authenticates the caller of the cluster it names by its token; if it cannot, it has answered the request.
func (a *API) identified(w http.ResponseWriter, r *http.Request, clusterID, token string) (evidence stationidentity.Evidence, ok bool) {
	evidence, err := a.authenticate(r.Context(), clusterID, token)
	if err == nil {
		return evidence, true
	}
	log.Printf("identity for cluster %q: %v", clusterID, err)
	if errors.Is(err, stationidentity.ErrIdentityUnavailable) {
		writeError(w, r, http.StatusServiceUnavailable, "identity verification unavailable")
	} else {
		writeError(w, r, http.StatusUnauthorized, "identity rejected")
	}
	return stationidentity.Evidence{}, false
}

// withinRate counts a request of the node for what against its limit; if it is over, it has answered the request.
func (a *API) withinRate(w http.ResponseWriter, r *http.Request, limiter *NodeLimiter, evidence stationidentity.Evidence, what string) bool {
	if limiter.Allow(evidence, a.Now()) {
		return true
	}
	w.Header().Set("Retry-After", "1")
	writeError(w, r, http.StatusTooManyRequests, what+" rate limit exceeded")
	return false
}

// authenticate returns ErrIdentityUnavailable when the identity could not be read; any other error denies it.
func (a *API) authenticate(ctx context.Context, clusterID, token string) (stationidentity.Evidence, error) {
	if clusterID == "" {
		return stationidentity.Evidence{}, stationidentity.ErrIdentityDenied
	}
	reader, err := a.Registry.Reader(ctx, clusterID)
	if err != nil {
		if errors.Is(err, stationidentity.ErrClusterNotRegistered) {
			return stationidentity.Evidence{}, err
		}
		return stationidentity.Evidence{}, fmt.Errorf("%w: %w", stationidentity.ErrIdentityUnavailable, err)
	}
	return reader.Authenticate(ctx, token)
}

func (a *API) observe(w http.ResponseWriter, r *http.Request, token string) {
	var req stationidentity.ObservationRequest
	if !decodeBody(w, r, &req) {
		return
	}
	e, ok := a.identified(w, r, req.ClusterID, token)
	if !ok {
		return
	}
	if err := req.Observation.Validate(a.Now()); err != nil {
		log.Printf("observation of %s/%s rejected: %v", req.ClusterID, e.NodeName, err)
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if !a.withinRate(w, r, a.ObservationLimiter, e, "observation") {
		return
	}
	if err := a.Observations.Store(r.Context(), e, req.Observation); err != nil {
		unavailable(w, r, "observation of "+req.ClusterID+"/"+e.NodeName, err, "observation storage unavailable")
		return
	}
	httpjson.Write(w, http.StatusAccepted, map[string]any{"accepted": true, "node_uid": e.NodeUID, "reported_at": a.Now().UTC()})
}
