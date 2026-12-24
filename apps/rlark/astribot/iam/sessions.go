package iam

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// sessionCookie carries a session's token for maxAge seconds; a negative age removes the cookie.
func (s *Server) sessionCookie(token string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: cookieName, Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.cookieSecure, SameSite: http.SameSiteLaxMode,
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if decodeJSON(w, r, &req) != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	u, refused := s.checkCredentials(r, strings.ToLower(strings.TrimSpace(req.Username)), req.Password)
	if refused != nil {
		writeError(w, refused.status, refused.message)
		return
	}
	token, expires, err := s.openSession(r, u)
	if err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	cookie := s.sessionCookie(token, int(s.ttl.Seconds()))
	cookie.Expires = expires
	http.SetCookie(w, cookie)
	s.audit(r, u, "login", u.Username, auditSuccess, nil)
	writeSession(w, token, u, expires)
}

// refusal is why a sign-in was turned down, as it is answered.
type refusal struct {
	status  int
	message string
}

// checkCredentials returns the account the name and password open, or records and returns why they open none.
func (s *Server) checkCredentials(r *http.Request, username, password string) (User, *refusal) {
	// No account has such a name, and it may be as long as the request body: it is neither counted nor recorded.
	if !validUsername(username) {
		s.audit(r, anonymous, "login", "", auditFailure, map[string]any{"reason": "invalid username"})
		return User{}, &refusal{http.StatusUnauthorized, "invalid credentials"}
	}
	ip := clientIP(r)
	if s.limited(username, ip) {
		s.audit(r, anonymous, "login", username, auditFailure, nil)
		return User{}, &refusal{http.StatusTooManyRequests, "too many attempts"}
	}
	u, err := s.store.GetUserByName(r.Context(), username)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return User{}, &refusal{http.StatusServiceUnavailable, "service unavailable"}
	}
	if u.Disabled {
		s.audit(r, u, "login", u.Username, auditFailure, map[string]any{"reason": "disabled"})
		return User{}, &refusal{http.StatusForbidden, "account disabled"}
	}
	if err != nil || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		s.failed(username, ip)
		s.audit(r, User{Username: username}, "login", username, auditFailure, nil)
		return User{}, &refusal{http.StatusUnauthorized, "invalid credentials"}
	}
	s.clearFailure(username, ip)
	if u.Role == roleRobotOperator && !s.admitsStationOperator(u) {
		s.audit(r, u, "login", username, auditDenied, map[string]any{"reason": "station operator not enabled for this user"})
		return User{}, &refusal{http.StatusForbidden, "station operator account is not enabled"}
	}
	return u, nil
}

// openSession starts a session of the user and returns its token and when it ends.
func (s *Server) openSession(r *http.Request, u User) (token string, expires time.Time, err error) {
	token = randomHex(32)
	now := time.Now().UTC()
	session := Session{
		ID: tokenHash(token), UserID: u.ID, CreatedAt: now, ExpiresAt: now.Add(s.ttl), LastSeenAt: now,
		UserAgent: r.UserAgent(), IP: clientIP(r),
	}
	if err := s.store.CreateSession(r.Context(), session); err != nil {
		return "", time.Time{}, err
	}
	if err := s.store.TouchLogin(r.Context(), u.ID, now); err != nil {
		_ = s.store.DeleteSession(r.Context(), session.ID)
		return "", time.Time{}, err
	}
	return token, session.ExpiresAt, nil
}

// writeSession answers with what the console needs to call the API as this session.
func writeSession(w http.ResponseWriter, token string, u User, expires time.Time) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "token": token, "role": u.Role, "expiresAt": expires, "user": publicUser(u),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, true)
	if !ok {
		return
	}
	if err := s.store.DeleteSession(r.Context(), a.session.ID); err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	s.audit(r, a.user, "logout", a.user.Username, auditSuccess, nil)
	http.SetCookie(w, s.sessionCookie("", -1))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, false)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": publicUser(a.user)})
}

// handleSession gives a console that holds the session cookie but not the token
// in its sessionStorage (a new tab, a bookmark) what it needs to call the API as
// this session again, so the person is not sent back through the sign-in page.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, false)
	if !ok {
		return
	}
	writeSession(w, a.token, a.user, a.session.ExpiresAt)
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, false)
	if !ok {
		return
	}
	sessions, err := s.store.ListSessions(r.Context(), a.user.ID, a.session.ID)
	if err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (s *Server) handleRevokeOthers(w http.ResponseWriter, r *http.Request) {
	a, ok := s.signedIn(w, r, true)
	if !ok {
		return
	}
	if err := s.store.DeleteOtherSessions(r.Context(), a.user.ID, a.session.ID); err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	s.audit(r, a.user, "revoke-sessions", a.user.Username, auditSuccess, nil)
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
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(a.user.PasswordHash), []byte(req.CurrentPassword)) != nil {
		s.audit(r, a.user, "password-change", a.user.Username, auditFailure, nil)
		writeError(w, http.StatusForbidden, "current password is incorrect")
		return
	}
	if !validPassword(req.NewPassword) {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	if err := s.store.SetPassword(r.Context(), a.user.ID, hashPassword(req.NewPassword)); err != nil {
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	s.audit(r, a.user, "password-change", a.user.Username, auditSuccess, nil)
	http.SetCookie(w, s.sessionCookie("", -1))
	w.WriteHeader(http.StatusNoContent)
}
