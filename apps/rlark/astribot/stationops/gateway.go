package stationops

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/authorization"
)

// Gateway checks the station credential and the shared policy before dispatch.
// The downstream mux must expose only narrowly scoped station handlers.
type Gateway struct {
	publicKey ed25519.PublicKey
	routes    http.Handler
}

type actorKey struct{}

func NewGateway(key ed25519.PublicKey, routes http.Handler) *Gateway {
	return &Gateway{publicKey: append(ed25519.PublicKey(nil), key...), routes: routes}
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if g.routes == nil {
		http.Error(w, "station gateway is unavailable", http.StatusServiceUnavailable)
		return
	}
	scheme, raw, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || !ok || raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		http.Error(w, "station credential required", http.StatusUnauthorized)
		return
	}
	actor, err := verifyRequest(g.publicKey, raw, r.Method, r.URL.RequestURI(), time.Now())
	if err != nil {
		http.Error(w, "station credential rejected", http.StatusUnauthorized)
		return
	}
	if !authorization.AllowsAPI(authorization.RobotOperatorRole, r.Method, r.URL.RequestURI()) {
		http.Error(w, "station operation forbidden", http.StatusForbidden)
		return
	}
	request := r.Clone(context.WithValue(r.Context(), actorKey{}, actor))
	request.Header.Del("Authorization")
	request.Header.Del("Cookie")
	request.Header.Set("X-IAM-User", actor)
	w.Header().Set("Cache-Control", "no-store")
	g.routes.ServeHTTP(w, request)
}
