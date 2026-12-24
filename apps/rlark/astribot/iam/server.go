package iam

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
)

const cookieName = "astribot_session"

type Server struct {
	store         Store
	ttl           time.Duration
	cookieSecure  bool
	upstream      map[Role]string
	submissionKey ed25519.PrivateKey
	stationKey    ed25519.PrivateKey
	stationCanary string
	mu            sync.Mutex
	failures      map[string]failureState
}

// NewServer serves IAM; a non-nil key enables signed workload attribution.
func NewServer(store Store, ttl time.Duration, cookieSecure bool, upstream map[Role]string, key ed25519.PrivateKey) *Server {
	return &Server{
		store: store, ttl: ttl, cookieSecure: cookieSecure, upstream: upstream, submissionKey: key,
		failures: map[string]failureState{},
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/iam/login", answered(s.handleLogin))
	mux.HandleFunc("POST /api/iam/logout", answered(s.handleLogout))
	mux.HandleFunc("GET /api/iam/me", answered(s.handleMe))
	mux.HandleFunc("GET /api/iam/session", answered(s.handleSession))
	mux.HandleFunc("POST /api/iam/password", answered(s.handlePassword))
	mux.HandleFunc("GET /api/iam/sessions", answered(s.handleSessions))
	mux.HandleFunc("POST /api/iam/sessions/revoke-others", answered(s.handleRevokeOthers))
	mux.HandleFunc("GET /api/iam/users", answered(s.handleListUsers))
	mux.HandleFunc("POST /api/iam/users", answered(s.handleCreateUser))
	mux.HandleFunc("PUT /api/iam/users/{id}", answered(s.handleUpdateUser))
	mux.HandleFunc("DELETE /api/iam/users/{id}", answered(s.handleDeleteUser))
	mux.HandleFunc("POST /api/iam/users/{id}/reset-password", answered(s.handleResetPassword))
	mux.HandleFunc("GET /api/iam/audit", answered(s.handleAudit))
	mux.HandleFunc("GET /internal/authorize", func(w http.ResponseWriter, r *http.Request) { s.handleAuthorize(w, r, false) })
	mux.HandleFunc("GET /internal/admit", func(w http.ResponseWriter, r *http.Request) { s.handleAdmit(w, r, false) })
	mux.HandleFunc("GET /internal/admin/authorize", func(w http.ResponseWriter, r *http.Request) { s.handleAuthorize(w, r, true) })
	mux.HandleFunc("GET /internal/admin/admit", func(w http.ResponseWriter, r *http.Request) { s.handleAdmit(w, r, true) })
	return securityHeaders(mux)
}

type authContext struct {
	user    User
	session Session
	token   string
}

// authenticate reads the caller's session, or returns why there is none.
func (s *Server) authenticate(r *http.Request, requireBearer bool) (authContext, error) {
	header := r.Header.Get("Authorization")
	token, hasBearer := bearer(header)
	if requireBearer && !hasBearer {
		return authContext{}, errUnauthorized
	}
	if header == "" {
		if c, err := r.Cookie(cookieName); err == nil {
			token = c.Value
		}
	}
	if token == "" {
		return authContext{}, errUnauthorized
	}
	session, user, err := s.store.GetSession(r.Context(), tokenHash(token), time.Now().UTC())
	if errors.Is(err, ErrNotFound) || err == nil && user.Disabled {
		return authContext{}, errUnauthorized
	}
	return authContext{user: user, session: session, token: token}, err
}

// requireAdmin authenticates an administrator's call, and records who was denied.
func (s *Server) requireAdmin(r *http.Request) (authContext, error) {
	a, err := s.authenticate(r, true)
	if err == errUnauthorized {
		s.audit(r, anonymous, "authorization", r.URL.Path, auditDenied, nil)
	}
	if err != nil {
		return a, err
	}
	if a.user.Role != RoleAdmin {
		s.audit(r, a.user, "authorization", r.URL.Path, auditDenied, nil)
		return a, errForbidden
	}
	return a, nil
}

// The results an audit event records.
const (
	auditSuccess = "success"
	auditFailure = "failure"
	auditDenied  = "denied"
)

// anonymous is the actor of an event nobody signed in for.
var anonymous = User{Username: "anonymous"}

func (s *Server) audit(r *http.Request, actor User, action, target, result string, detail map[string]any) {
	event := AuditEvent{
		Time: time.Now().UTC(), Actor: actor.Username, ActorID: actor.ID,
		Action: action, Target: target, Result: result, IP: clientIP(r), Detail: detail,
	}
	if err := s.store.InsertAudit(r.Context(), event); err != nil {
		slog.Error("persist IAM audit event", "action", action, "error", err)
	}
}

func publicUser(u User) User {
	u.PasswordHash = ""
	return u
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// randomHex is n random bytes in hexadecimal; crypto/rand cannot fail.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func validRole(role Role) bool {
	return role == RoleAdmin || role == RoleOperator || role == RoleViewer
}
