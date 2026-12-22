package iam

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/rlinf/rlark/apps/rlark/astribot/authorization"
	"github.com/rlinf/rlark/apps/rlark/astribot/submission"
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
	return &Server{store: store, ttl: ttl, cookieSecure: cookieSecure, upstream: upstream, submissionKey: key, failures: map[string]failureState{}}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) })
	mux.HandleFunc("POST /api/iam/login", s.handleLogin)
	mux.HandleFunc("POST /api/iam/logout", s.handleLogout)
	mux.HandleFunc("GET /api/iam/me", s.handleMe)
	mux.HandleFunc("GET /api/iam/session", s.handleSession)
	mux.HandleFunc("POST /api/iam/password", s.handlePassword)
	mux.HandleFunc("GET /api/iam/sessions", s.handleSessions)
	mux.HandleFunc("POST /api/iam/sessions/revoke-others", s.handleRevokeOthers)
	mux.HandleFunc("GET /api/iam/users", s.handleListUsers)
	mux.HandleFunc("POST /api/iam/users", s.handleCreateUser)
	mux.HandleFunc("PUT /api/iam/users/{id}", s.handleUpdateUser)
	mux.HandleFunc("DELETE /api/iam/users/{id}", s.handleDeleteUser)
	mux.HandleFunc("POST /api/iam/users/{id}/reset-password", s.handleResetPassword)
	mux.HandleFunc("GET /api/iam/audit", s.handleAudit)
	mux.HandleFunc("GET /internal/authorize", func(w http.ResponseWriter, r *http.Request) { s.handleAuthorize(w, r, false) })
	mux.HandleFunc("GET /internal/admit", func(w http.ResponseWriter, r *http.Request) { s.handleAdmit(w, r, false) })
	mux.HandleFunc("GET /internal/admin/authorize", func(w http.ResponseWriter, r *http.Request) { s.handleAuthorize(w, r, true) })
	mux.HandleFunc("GET /internal/admin/admit", func(w http.ResponseWriter, r *http.Request) { s.handleAdmit(w, r, true) })
	return securityHeaders(mux)
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if decodeJSON(w, r, &req) != nil {
		writeError(w, 400, "invalid request")
		return
	}
	username := strings.ToLower(strings.TrimSpace(req.Username))
	// No account has such a name, and it may be as long as the request body: it is neither counted nor recorded.
	if !validUsername(username) {
		s.audit(r, "anonymous", "", "login", "", "failure", map[string]any{"reason": "invalid username"})
		writeError(w, 401, "invalid credentials")
		return
	}
	ip := clientIP(r)
	if s.limited(username, ip) {
		s.audit(r, "anonymous", "", "login", username, "failure", nil)
		writeError(w, 429, "too many attempts")
		return
	}
	u, err := s.store.Authenticate(r.Context(), username)
	if err != nil && !errors.Is(err, ErrNotFound) {
		writeError(w, 503, "service unavailable")
		return
	}
	if err == nil && u.Disabled {
		s.audit(r, u.Username, u.ID, "login", u.Username, "failure", map[string]any{"reason": "disabled"})
		writeError(w, 403, "account disabled")
		return
	}
	if errors.Is(err, ErrNotFound) || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)) != nil {
		s.failed(username, ip)
		s.audit(r, username, "", "login", username, "failure", nil)
		writeError(w, 401, "invalid credentials")
		return
	}
	s.clearFailure(username, ip)
	if u.Role == roleRobotOperator && !s.admitsStationOperator(u) {
		s.audit(r, u.Username, u.ID, "login", username, "denied", map[string]any{"reason": "station operator not enabled for this user"})
		writeError(w, http.StatusForbidden, "station operator account is not enabled")
		return
	}
	token, err := randomToken()
	if err != nil {
		writeError(w, 500, "internal error")
		return
	}
	now := time.Now().UTC()
	expires := now.Add(s.ttl)
	hash := tokenHash(token)
	if err = s.store.CreateSession(r.Context(), Session{ID: hash, UserID: u.ID, CreatedAt: now, ExpiresAt: expires, LastSeenAt: now, UserAgent: r.UserAgent(), IP: ip}); err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	if err = s.store.TouchLogin(r.Context(), u.ID, now); err != nil {
		_ = s.store.DeleteSession(r.Context(), hash)
		writeError(w, 503, "service unavailable")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", Expires: expires, MaxAge: int(s.ttl.Seconds()), HttpOnly: true, Secure: s.cookieSecure, SameSite: http.SameSiteLaxMode})
	s.audit(r, u.Username, u.ID, "login", u.Username, "success", nil)
	writeJSON(w, 200, map[string]any{"ok": true, "token": token, "role": u.Role, "expiresAt": expires, "user": publicUser(u)})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, true)
	if !ok {
		return
	}
	if err := s.store.DeleteSession(r.Context(), a.session.ID); err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	s.audit(r, a.user.Username, a.user.ID, "logout", a.user.Username, "success", nil)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.cookieSecure, SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, false)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"user": publicUser(a.user)})
}

// handleSession gives a console that holds the session cookie but not the token
// in its sessionStorage (a new tab, a bookmark) what it needs to call the API as
// this session again, so the person is not sent back through the sign-in page.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, false)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "token": a.token, "role": a.user.Role, "expiresAt": a.session.ExpiresAt, "user": publicUser(a.user)})
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, false)
	if !ok {
		return
	}
	sessions, err := s.store.ListSessions(r.Context(), a.user.ID, a.session.ID)
	if err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"sessions": sessions})
}
func (s *Server) handleRevokeOthers(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, true)
	if !ok {
		return
	}
	if err := s.store.DeleteOtherSessions(r.Context(), a.user.ID, a.session.ID); err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	s.audit(r, a.user.Username, a.user.ID, "revoke-sessions", a.user.Username, "success", nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, true)
	if !ok {
		return
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if decodeJSON(w, r, &req) != nil {
		writeError(w, 400, "invalid request")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(a.user.PasswordHash), []byte(req.CurrentPassword)) != nil {
		s.audit(r, a.user.Username, a.user.ID, "password-change", a.user.Username, "failure", nil)
		writeError(w, 403, "current password is incorrect")
		return
	}
	if !validPassword(req.NewPassword) {
		writeError(w, 400, "password must be at least 8 characters")
		return
	}
	if err := s.store.SetPassword(r.Context(), a.user.ID, hashPassword(req.NewPassword)); err != nil {
		writeError(w, 503, "service unavailable")
		return
	}
	s.audit(r, a.user.Username, a.user.ID, "password-change", a.user.Username, "success", nil)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.cookieSecure, SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}

// admitSession reads what nginx asks about (the method and the address as the browser wrote them; a subrequest's
// own URI is the internal location's) and the caller's session, and keeps non-administrators off adminOnly
// endpoints. Otherwise it answers the request itself and says not ok; audited also records why it refused.
func (s *Server) admitSession(w http.ResponseWriter, r *http.Request, adminOnly, audited bool) (method, uri string, a authContext, ok bool) {
	method, uri = r.Header.Get("X-Original-Method"), r.Header.Get("X-Original-URI")
	if method == "" || uri == "" {
		if audited {
			s.audit(r, "anonymous", "", "authorization", "", "failure", map[string]any{"reason": "missing original request metadata"})
		}
		w.WriteHeader(403)
		return "", "", a, false
	}
	a, code := s.authenticate(r, false)
	if code != 0 {
		if audited {
			s.audit(r, "anonymous", "", "authorization", uri, "failure", map[string]any{"method": method})
		}
		w.WriteHeader(code)
		return "", "", a, false
	}
	if adminOnly && a.user.Role != RoleAdmin {
		s.audit(r, a.user.Username, a.user.ID, "authorization", uri, "denied", map[string]any{"method": method, "reason": "public administrator access required"})
		w.WriteHeader(http.StatusForbidden)
		return "", "", a, false
	}
	return method, uri, a, true
}

// handleAuthorize answers for a request nginx routes to the Gateway (its /api/
// location): the session, the role's permission for the method and the path,
// then the role's upstream token. nginx picks this endpoint by the location the
// normalized address matched, so an address written another way (//api/…,
// /%61pi/…) is judged as the API call it is, never as a page.
func (s *Server) handleAuthorize(w http.ResponseWriter, r *http.Request, adminOnly bool) {
	method, uri, a, ok := s.admitSession(w, r, adminOnly, true)
	if !ok {
		return
	}
	if method != "GET" && method != "HEAD" && r.Header.Get("Authorization") == "" {
		s.audit(r, a.user.Username, a.user.ID, "authorization", uri, "denied", map[string]any{"method": method, "reason": "bearer required"})
		w.WriteHeader(401)
		return
	}
	if a.user.Role == roleRobotOperator {
		s.authorizeStationRequest(w, r, a.user, method, uri)
		return
	}
	if !authorization.AllowsAPI(string(a.user.Role), method, uri) {
		s.audit(r, a.user.Username, a.user.ID, "authorization", uri, "denied", map[string]any{"method": method})
		w.WriteHeader(403)
		return
	}
	if s.upstream[a.user.Role] == "" {
		w.WriteHeader(503)
		return
	}
	if method == http.MethodPost && len(s.submissionKey) != 0 {
		p, _ := authorization.APIPath(uri)
		if p == "/api/v1/rlinf.io/v1alpha1/jobs" || p == "/api/v1/rlinf.io/v1alpha1/workflows" {
			assertion, err := submission.Sign(s.submissionKey, a.user.ID, a.user.Username, "astribot-iam-"+string(a.user.Role), p, time.Now())
			if err != nil {
				slog.Error("sign workload submission assertion", "error", err)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set(submission.Header, assertion)
		}
	}
	w.Header().Set("X-IAM-Upstream", s.upstream[a.user.Role])
	w.Header().Set("X-IAM-User", a.user.Username)
	w.WriteHeader(200)
}

// handleAdmit answers for one of the console's pages (nginx's other locations).
// The pages are static and each business call authorizes on its own, so a
// session is the whole of it; nothing is written through a page. Successful
// page views are not audited, while role denials are.
func (s *Server) handleAdmit(w http.ResponseWriter, r *http.Request, adminOnly bool) {
	method, uri, a, ok := s.admitSession(w, r, adminOnly, false)
	if !ok {
		return
	}
	if method != "GET" && method != "HEAD" {
		s.audit(r, a.user.Username, a.user.ID, "authorization", uri, "denied", map[string]any{"method": method, "reason": "a page is only read"})
		w.WriteHeader(403)
		return
	}
	pagePath, err := url.PathUnescape(strings.SplitN(uri, "?", 2)[0])
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if a.user.Role == roleRobotOperator && !s.admitsStationOperator(a.user) {
		w.Header().Set("X-IAM-Page-Redirect", "/login")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !authorization.AllowsPage(string(a.user.Role), method, pagePath) {
		if s.admitsStationOperator(a.user) {
			w.Header().Set("X-IAM-Page-Redirect", "/admin/stations")
		}
		s.audit(r, a.user.Username, a.user.ID, "authorization", uri, "denied", map[string]any{"reason": "page is outside role policy"})
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if s.admitsStationOperator(a.user) {
		w.Header().Set("X-IAM-Route", "station-operator")
	}
	w.Header().Set("X-IAM-User", a.user.Username)
	w.WriteHeader(200)
}

type authContext struct {
	user    User
	session Session
	token   string
}

func (s *Server) authenticate(r *http.Request, requireBearer bool) (authContext, int) {
	authorization := r.Header.Get("Authorization")
	token, hasBearer := bearer(authorization)
	if requireBearer && !hasBearer {
		return authContext{}, 401
	}
	if authorization == "" && token == "" {
		if c, err := r.Cookie(cookieName); err == nil {
			token = c.Value
		}
	}
	if token == "" {
		return authContext{}, 401
	}
	session, user, err := s.store.GetSession(r.Context(), tokenHash(token), time.Now().UTC())
	if err != nil && !errors.Is(err, ErrNotFound) {
		return authContext{}, 503
	}
	if err != nil || user.Disabled {
		return authContext{}, 401
	}
	return authContext{user: user, session: session, token: token}, 0
}

// signedIn authenticates a console call and answers it when it is not signed in.
func (s *Server) signedIn(w http.ResponseWriter, r *http.Request, requireBearer bool) (authContext, bool) {
	a, code := s.authenticate(r, requireBearer)
	if code != 0 {
		writeError(w, code, "unauthorized")
	}
	return a, code == 0
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (authContext, bool) {
	a, code := s.authenticate(r, true)
	if code != 0 {
		message := "unauthorized"
		if code == 503 {
			message = "service unavailable"
		} else {
			s.audit(r, "anonymous", "", "authorization", r.URL.Path, "denied", nil)
		}
		writeError(w, code, message)
		return authContext{}, false
	}
	if a.user.Role != RoleAdmin {
		writeError(w, 403, "forbidden")
		s.audit(r, a.user.Username, a.user.ID, "authorization", r.URL.Path, "denied", nil)
		return authContext{}, false
	}
	return a, true
}

func (s *Server) audit(r *http.Request, actor, actorID, action, target, result string, detail map[string]any) {
	if err := s.store.InsertAudit(r.Context(), AuditEvent{Time: time.Now().UTC(), Actor: actor, ActorID: actorID, Action: action, Target: target, Result: result, IP: clientIP(r), Detail: detail}); err != nil {
		slog.Error("persist IAM audit event", "action", action, "error", err)
	}
}
func publicUser(u User) User { u.PasswordHash = ""; return u }
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func bearer(value string) (string, bool) {
	parts := strings.Fields(value)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}
func validRole(role Role) bool {
	return role == RoleAdmin || role == RoleOperator || role == RoleViewer
}

// clientIP is the address audit records and the login backoff key on. The
// service sits behind the console's nginx in every supported deployment, so
// the proxy's X-Real-IP / X-Forwarded-For name the real client; the socket
// address is only the fallback for direct calls.
func clientIP(r *http.Request) string {
	if real := strings.TrimSpace(r.Header.Get("X-Real-IP")); real != "" && net.ParseIP(real) != nil {
		return real
	}
	forwarded := r.Header.Get("X-Forwarded-For")
	if forwarded != "" {
		first, _, _ := strings.Cut(forwarded, ",")
		first = strings.TrimSpace(first)
		if net.ParseIP(first) != nil {
			return first
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("multiple JSON values")
	}
	return nil
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
