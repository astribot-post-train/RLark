package iam

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/authorization"
	"github.com/rlinf/rlark/apps/rlark/astribot/submission"
)

// admitSession reads what nginx asks about (the method and the address as the browser wrote them; a subrequest's
// own URI is the internal location's) and the caller's session, and keeps non-administrators off adminOnly
// endpoints. Otherwise it answers the request itself and says not ok; audited also records why it refused.
func (s *Server) admitSession(w http.ResponseWriter, r *http.Request, adminOnly, audited bool) (method, uri string, a authContext, ok bool) {
	method, uri = r.Header.Get("X-Original-Method"), r.Header.Get("X-Original-URI")
	if method == "" || uri == "" {
		if audited {
			s.audit(r, anonymous, "authorization", "", auditFailure, map[string]any{"reason": "missing original request metadata"})
		}
		w.WriteHeader(http.StatusForbidden)
		return "", "", a, false
	}
	a, code := s.authenticate(r, false)
	if code != 0 {
		if audited {
			s.audit(r, anonymous, "authorization", uri, auditFailure, map[string]any{"method": method})
		}
		w.WriteHeader(code)
		return "", "", a, false
	}
	if adminOnly && a.user.Role != RoleAdmin {
		s.audit(r, a.user, "authorization", uri, auditDenied, map[string]any{"method": method, "reason": "public administrator access required"})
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
	if method != http.MethodGet && method != http.MethodHead && r.Header.Get("Authorization") == "" {
		s.audit(r, a.user, "authorization", uri, auditDenied, map[string]any{"method": method, "reason": "bearer required"})
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if a.user.Role == roleRobotOperator {
		s.authorizeStationRequest(w, r, a.user, method, uri)
		return
	}
	if !authorization.AllowsAPI(string(a.user.Role), method, uri) {
		s.audit(r, a.user, "authorization", uri, auditDenied, map[string]any{"method": method})
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if s.upstream[a.user.Role] == "" {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if err := s.signSubmission(w.Header(), a.user, method, uri); err != nil {
		slog.Error("sign workload submission assertion", "error", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("X-IAM-Upstream", s.upstream[a.user.Role])
	w.Header().Set("X-IAM-User", a.user.Username)
	w.WriteHeader(http.StatusOK)
}

// signSubmission has a new job or workflow carry who submits it, when the server holds the signing key.
func (s *Server) signSubmission(header http.Header, user User, method, uri string) error {
	path, _ := authorization.APIPath(uri)
	submits := path == "/api/v1/rlinf.io/v1alpha1/jobs" || path == "/api/v1/rlinf.io/v1alpha1/workflows"
	if s.submissionKey == nil || method != http.MethodPost || !submits {
		return nil
	}
	assertion, err := submission.Sign(s.submissionKey, user.ID, user.Username, "astribot-iam-"+string(user.Role), path, time.Now())
	if err != nil {
		return err
	}
	header.Set(submission.Header, assertion)
	return nil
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
	if method != http.MethodGet && method != http.MethodHead {
		s.audit(r, a.user, "authorization", uri, auditDenied, map[string]any{"method": method, "reason": "a page is only read"})
		w.WriteHeader(http.StatusForbidden)
		return
	}
	path, _, _ := strings.Cut(uri, "?")
	pagePath, err := url.PathUnescape(path)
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
		s.audit(r, a.user, "authorization", uri, auditDenied, map[string]any{"reason": "page is outside role policy"})
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if s.admitsStationOperator(a.user) {
		w.Header().Set("X-IAM-Route", "station-operator")
	}
	w.Header().Set("X-IAM-User", a.user.Username)
	w.WriteHeader(http.StatusOK)
}
