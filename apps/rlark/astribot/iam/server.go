package iam

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"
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
	mux.HandleFunc("POST /api/iam/logout", s.signedIn(true, s.handleLogout))
	mux.HandleFunc("GET /api/iam/me", s.signedIn(false, s.handleMe))
	mux.HandleFunc("GET /api/iam/session", s.signedIn(false, s.handleSession))
	mux.HandleFunc("POST /api/iam/password", s.signedIn(true, s.handlePassword))
	mux.HandleFunc("GET /api/iam/sessions", s.signedIn(false, s.handleSessions))
	mux.HandleFunc("POST /api/iam/sessions/revoke-others", s.signedIn(true, s.handleRevokeOthers))
	mux.HandleFunc("GET /api/iam/users", s.adminOnly(s.handleListUsers))
	mux.HandleFunc("POST /api/iam/users", s.adminOnly(s.handleCreateUser))
	mux.HandleFunc("PUT /api/iam/users/{id}", s.onUser(s.handleUpdateUser))
	mux.HandleFunc("DELETE /api/iam/users/{id}", s.onUser(s.handleDeleteUser))
	mux.HandleFunc("POST /api/iam/users/{id}/reset-password", s.onUser(s.handleResetPassword))
	mux.HandleFunc("GET /api/iam/audit", s.adminOnly(s.handleAudit))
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

// sessionCall is a console call of the session in authContext.
type sessionCall func(http.ResponseWriter, *http.Request, authContext) error

// signedIn serves a call to whoever is signed in; with requireBearer the session's cookie alone is not enough.
func (s *Server) signedIn(requireBearer bool, call sessionCall) http.HandlerFunc {
	return answered(func(w http.ResponseWriter, r *http.Request) error {
		a, err := s.authenticate(r, requireBearer)
		if err != nil {
			return err
		}
		return call(w, r, a)
	})
}

// adminOnly serves a call to administrators, and records who was denied.
func (s *Server) adminOnly(call sessionCall) http.HandlerFunc {
	return answered(func(w http.ResponseWriter, r *http.Request) error {
		a, err := s.authenticate(r, true)
		if err == errUnauthorized {
			s.audit(r, anonymous, "authorization", r.URL.Path, auditDenied, nil)
		}
		if err != nil {
			return err
		}
		if a.user.Role != RoleAdmin {
			s.audit(r, a.user, "authorization", r.URL.Path, auditDenied, nil)
			return errForbidden
		}
		return call(w, r, a)
	})
}

// onUser serves an administrator's call about the user the path names.
func (s *Server) onUser(call func(http.ResponseWriter, *http.Request, authContext, User) error) http.HandlerFunc {
	return s.adminOnly(func(w http.ResponseWriter, r *http.Request, a authContext) error {
		target, err := s.store.GetUser(r.Context(), r.PathValue("id"))
		if errors.Is(err, ErrNotFound) {
			return &refusal{http.StatusNotFound, "user not found"}
		}
		if err != nil {
			return err
		}
		return call(w, r, a, target)
	})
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

func tokenHash(token string) string {
	return digest.Hex([]byte(token))
}

// randomHex is n random bytes in hexadecimal; crypto/rand cannot fail.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
