package iam

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestDeniedRequestsAreRecordedOnceWithTheirReason(t *testing.T) {
	for name, test := range map[string]struct {
		endpoint, method, uri, user string
		status                      int
		want                        []AuditEvent
	}{
		"call without metadata": {"authorize", "", "/api/v1/clusters", "", 403,
			[]AuditEvent{{Actor: "anonymous", Result: "failure", Detail: map[string]any{"reason": "missing original request metadata"}}}},
		"call without a session": {"authorize", "GET", "/api/v1/clusters", "", 401,
			[]AuditEvent{{Actor: "anonymous", Target: "/api/v1/clusters", Result: "failure", Detail: map[string]any{"method": "GET"}}}},
		"write by cookie alone": {"authorize", "POST", "/api/v1/images", "viewer", 401,
			[]AuditEvent{{Actor: "viewer", Target: "/api/v1/images", Result: "denied", Detail: map[string]any{"method": "POST", "reason": "bearer required"}}}},
		"call outside the policy": {"authorize", "GET", "/api/v1/users", "viewer", 403,
			[]AuditEvent{{Actor: "viewer", Target: "/api/v1/users", Result: "denied", Detail: map[string]any{"method": "GET"}}}},
		"call without an upstream": {"authorize", "GET", "/api/v1/clusters", "viewer", 503, nil},
		"administrator's endpoint": {"admin/admit", "GET", "/", "viewer", 403,
			[]AuditEvent{{Actor: "viewer", Target: "/", Result: "denied", Detail: map[string]any{"method": "GET", "reason": "public administrator access required"}}}},
		"page without metadata":  {"admit", "", "/", "", 403, nil},
		"page without a session": {"admit", "GET", "/", "", 401, nil},
		"write through a page": {"admit", "POST", "/", "viewer", 403,
			[]AuditEvent{{Actor: "viewer", Target: "/", Result: "denied", Detail: map[string]any{"method": "POST", "reason": "a page is only read"}}}},
		"page outside the policy": {"admit", "GET", "/admin/iam", "viewer", 403,
			[]AuditEvent{{Actor: "viewer", Target: "/admin/iam", Result: "denied", Detail: map[string]any{"reason": "page is outside role policy"}}}},
		"page":                  {"admit", "GET", "/", "viewer", 200, nil},
		"unreadable page":       {"admit", "GET", "/%zz", "viewer", 403, nil},
		"robot operator's page": {"admit", "GET", "/admin/stations", "robot", 403, nil},
		"robot operator's call": {"authorize", "GET", "/api/v1/clusters", "robot", 403, []AuditEvent{{Actor: "robot", Target: "/api/v1/clusters", Result: "denied", Detail: map[string]any{"method": "GET"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			store := newMemoryStore()
			for user, role := range map[string]Role{"viewer": RoleViewer, "robot": roleRobotOperator} {
				store.users[user] = User{ID: user, Username: user, Role: role}
				store.sessions[tokenHash(user)] = Session{ID: tokenHash(user), UserID: user, ExpiresAt: time.Now().Add(time.Hour)}
			}
			request := httptest.NewRequest(http.MethodGet, "/internal/"+test.endpoint, nil)
			request.Header.Set("X-Original-Method", test.method)
			request.Header.Set("X-Original-URI", test.uri)
			if test.user != "" {
				request.AddCookie(&http.Cookie{Name: cookieName, Value: test.user})
			}
			response := httptest.NewRecorder()
			NewServer(store, time.Hour, false, nil, nil).Handler().ServeHTTP(response, request)
			var recorded []AuditEvent
			for _, event := range store.events {
				recorded = append(recorded, AuditEvent{Actor: event.Actor, Target: event.Target, Result: event.Result, Detail: event.Detail})
			}
			if response.Code != test.status || !reflect.DeepEqual(recorded, test.want) {
				t.Fatalf("status %d, want %d; recorded %+v, want %+v", response.Code, test.status, recorded, test.want)
			}
		})
	}
}
