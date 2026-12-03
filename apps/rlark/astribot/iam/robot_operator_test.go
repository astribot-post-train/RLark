package iam

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/authorization"
)

func TestStagedRobotOperatorPolicyDoesNotActivateLegacyAccounts(t *testing.T) {
	store := newMemoryStore()
	role := Role(authorization.RobotOperatorRole)
	store.users["legacy-robot"] = User{ID: "legacy-robot", Username: "legacy-robot", Role: role}
	const session = "fixture-legacy-session"
	if err := store.CreateSession(context.Background(), Session{
		ID: tokenHash(session), UserID: "legacy-robot", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	handler := NewServer(store, time.Hour, false, map[Role]string{role: "fixture-upstream"}).Handler()
	for _, test := range []struct{ endpoint, method, path string }{
		{"/internal/admit", http.MethodGet, "/admin/stations"},
		{"/internal/authorize", http.MethodGet, "/api/v1/station/summary"},
		{"/internal/authorize", http.MethodPut, "/api/v1/rlinf.io/v1alpha1/robots/power"},
	} {
		request := httptest.NewRequest(http.MethodGet, test.endpoint, nil)
		request.Header.Set("X-Original-Method", test.method)
		request.Header.Set("X-Original-URI", test.path)
		request.Header.Set("Authorization", "Bearer "+session)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden || response.Header().Get("X-IAM-Upstream") != "" {
			t.Errorf("%s %s: status %d, want 403 without an upstream credential", test.method, test.path, response.Code)
		}
	}
}
