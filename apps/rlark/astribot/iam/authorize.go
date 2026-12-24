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

// askedRequest is a request nginx asks about: its method and address as the browser wrote them, and who sent it.
type askedRequest struct {
	method, uri string
	user        User
}

// writes says whether the request may change something.
func (asked askedRequest) writes() bool {
	return asked.method != http.MethodGet && asked.method != http.MethodHead
}

// denial is why a request is not let through: the status, and what the audit log keeps of it. Without a result
// nothing is recorded.
type denial struct {
	status int
	result string
	detail map[string]any
}

// readAsked reads the request nginx asks about (a subrequest's own URI is the internal location's) and its session,
// and keeps non-administrators off adminOnly endpoints.
func (s *Server) readAsked(r *http.Request, adminOnly bool) (askedRequest, *denial) {
	asked := askedRequest{method: r.Header.Get("X-Original-Method"), uri: r.Header.Get("X-Original-URI"), user: anonymous}
	if asked.method == "" || asked.uri == "" {
		return askedRequest{user: anonymous}, &denial{http.StatusForbidden, auditFailure,
			map[string]any{"reason": "missing original request metadata"}}
	}
	a, err := s.authenticate(r, false)
	if err != nil {
		return asked, &denial{refusalOf(err).status, auditFailure, map[string]any{"method": asked.method}}
	}
	asked.user = a.user
	if adminOnly && a.user.Role != RoleAdmin {
		return asked, &denial{http.StatusForbidden, auditDenied,
			map[string]any{"method": asked.method, "reason": "public administrator access required"}}
	}
	return asked, nil
}

// answerAsked tells nginx whether the request goes on, and records a denial that is to be recorded.
func (s *Server) answerAsked(w http.ResponseWriter, r *http.Request, asked askedRequest, denied *denial) {
	if denied == nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	if denied.result != "" {
		s.audit(r, asked.user, "authorization", asked.uri, denied.result, denied.detail)
	}
	w.WriteHeader(denied.status)
}

// handleAuthorize answers for a request nginx routes to the Gateway (its /api/
// location): the session, the role's permission for the method and the path,
// then the role's upstream token. nginx picks this endpoint by the location the
// normalized address matched, so an address written another way (//api/…,
// /%61pi/…) is judged as the API call it is, never as a page.
func (s *Server) handleAuthorize(w http.ResponseWriter, r *http.Request, adminOnly bool) {
	asked, denied := s.readAsked(r, adminOnly)
	if denied == nil {
		denied = s.authorizeCall(w.Header(), asked, r.Header.Get("Authorization") != "")
	}
	s.answerAsked(w, r, asked, denied)
}

// authorizeCall judges an API call and gives nginx the headers it goes upstream with. The session's cookie alone is not
// enough for a write.
func (s *Server) authorizeCall(header http.Header, asked askedRequest, hasBearer bool) *denial {
	if asked.writes() && !hasBearer {
		return &denial{http.StatusUnauthorized, auditDenied, map[string]any{"method": asked.method, "reason": "bearer required"}}
	}
	if asked.user.Role == roleRobotOperator {
		return s.authorizeStationCall(header, asked)
	}
	role := asked.user.Role
	if !authorization.AllowsAPI(string(role), asked.method, asked.uri) {
		return &denial{http.StatusForbidden, auditDenied, map[string]any{"method": asked.method}}
	}
	if s.upstream[role] == "" {
		return &denial{status: http.StatusServiceUnavailable}
	}
	if err := s.signSubmission(header, asked); err != nil {
		slog.Error("sign workload submission assertion", "error", err)
		return &denial{status: http.StatusServiceUnavailable}
	}
	header.Set("X-IAM-Upstream", s.upstream[role])
	header.Set("X-IAM-User", asked.user.Username)
	return nil
}

// signSubmission has a new job or workflow carry who submits it, when the server holds the signing key.
func (s *Server) signSubmission(header http.Header, asked askedRequest) error {
	path, _ := authorization.APIPath(asked.uri)
	submits := path == "/api/v1/rlinf.io/v1alpha1/jobs" || path == "/api/v1/rlinf.io/v1alpha1/workflows"
	if s.submissionKey == nil || asked.method != http.MethodPost || !submits {
		return nil
	}
	user := asked.user
	assertion, err := submission.Sign(s.submissionKey, user.ID, user.Username, "astribot-iam-"+string(user.Role), path, time.Now())
	if err != nil {
		return err
	}
	header.Set(submission.Header, assertion)
	return nil
}

// handleAdmit answers for one of the console's pages (nginx's other locations).
// The pages are static and each business call authorizes on its own, so a
// session is the whole of it; nothing is written through a page. Page views,
// and those without a session, are not audited, while role denials are.
func (s *Server) handleAdmit(w http.ResponseWriter, r *http.Request, adminOnly bool) {
	asked, denied := s.readAsked(r, adminOnly)
	if denied == nil {
		denied = s.admitPage(w.Header(), asked)
	} else if denied.result == auditFailure {
		denied.result = ""
	}
	s.answerAsked(w, r, asked, denied)
}

// admitPage judges a page view and gives nginx the headers it is served with, or where else to send the browser.
func (s *Server) admitPage(header http.Header, asked askedRequest) *denial {
	if asked.writes() {
		return &denial{http.StatusForbidden, auditDenied, map[string]any{"method": asked.method, "reason": "a page is only read"}}
	}
	path, _, _ := strings.Cut(asked.uri, "?")
	page, err := url.PathUnescape(path)
	if err != nil {
		return &denial{status: http.StatusForbidden}
	}
	stationOperator := s.admitsStationOperator(asked.user)
	if asked.user.Role == roleRobotOperator && !stationOperator {
		header.Set("X-IAM-Page-Redirect", "/login")
		return &denial{status: http.StatusForbidden}
	}
	if !authorization.AllowsPage(string(asked.user.Role), asked.method, page) {
		if stationOperator {
			header.Set("X-IAM-Page-Redirect", "/admin/stations")
		}
		return &denial{http.StatusForbidden, auditDenied, map[string]any{"reason": "page is outside role policy"}}
	}
	if stationOperator {
		header.Set("X-IAM-Route", "station-operator")
	}
	header.Set("X-IAM-User", asked.user.Username)
	return nil
}
