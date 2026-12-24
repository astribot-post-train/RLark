package iam

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/authorization"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationops"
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
	handler := NewServer(store, time.Hour, false, map[Role]string{role: "fixture-upstream"}, nil).Handler()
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

func TestStationOperatorCredentialReachesOnlyDedicatedGateway(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, wrongKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	store := newMemoryStore()
	store.users["robot-operator-fixture"] = User{ID: "robot-operator-fixture", Role: roleRobotOperator, Username: "fixture"}
	const session = "fixture-operator-session"
	if err := store.CreateSession(t.Context(), Session{
		ID: tokenHash(session), UserID: "robot-operator-fixture", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(store, time.Hour, false, nil, wrongKey)
	if err := server.ConfigureStationOperator(wrongKey); err == nil {
		t.Fatal("shared workload signing key was accepted")
	}
	if err := server.ConfigureStationOperator(private); err != nil {
		t.Fatal(err)
	}
	iam := server.Handler()
	call := func(endpoint, method, path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, endpoint, nil)
		request.Header.Set("Authorization", "Bearer "+session)
		request.Header.Set("X-Original-Method", method)
		request.Header.Set("X-Original-URI", path)
		response := httptest.NewRecorder()
		iam.ServeHTTP(response, request)
		return response
	}
	if response := call("/internal/admit", http.MethodGet, "/admin/stations"); response.Code != 200 ||
		response.Header().Get("X-IAM-Route") != "station-operator" {
		t.Fatalf("station page response: %d", response.Code)
	}
	if response := call("/internal/admit", http.MethodGet, "/jobs"); response.Code != 403 ||
		response.Header().Get("X-IAM-Page-Redirect") != "/admin/stations" {
		t.Fatalf("jobs page response: %d", response.Code)
	}
	if response := call("/internal/authorize", http.MethodGet, "/api/v1/users"); response.Code != 403 ||
		response.Header().Get("X-IAM-Upstream") != "" {
		t.Fatalf("IAM issued an unrelated credential: %d", response.Code)
	}
	const target = "/api/v1/rlinf.io/v1alpha1/nodes/r1/machine-restart?namespace=member"
	response := call("/internal/authorize", http.MethodPost, target)
	credential := response.Header().Get("X-IAM-Upstream")
	if response.Code != 200 || credential == "" || response.Header().Get("X-IAM-Route") != "station-operator" {
		t.Fatalf("IAM did not route to the station gateway: %d", response.Code)
	}
	commands, journal := http.NewServeMux(), &submitted{}
	stationops.CommandRoutes{Targets: memberStation{}, Restarts: journal}.Register(commands)
	gateway := stationops.NewGateway(public, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-IAM-User") != "" {
			t.Error("gateway passed on untrusted account information")
		}
		commands.ServeHTTP(w, r)
	}))
	for _, check := range []struct {
		path string
		want int
	}{{target, 202}, {strings.Replace(target, "r1", "r2", 1), 401}} {
		body := strings.NewReader(`{"cluster_id":"test","node_uid":"instance","request_id":"once"}`)
		request := httptest.NewRequest(http.MethodPost, check.path, body)
		request.Header.Set("Authorization", "Bearer "+credential)
		request.Header.Set("X-IAM-User", "admin")
		recorder := httptest.NewRecorder()
		gateway.ServeHTTP(recorder, request)
		if recorder.Code != check.want {
			t.Errorf("status %s = %d, want %d", check.path, recorder.Code, check.want)
		}
	}
	if len(journal.actors) != 1 || journal.actors[0] != "robot-operator-fixture" {
		t.Errorf("commands were recorded for %v, want the signed-in account", journal.actors)
	}
}

// memberStation finds every target, in the agent namespace "member".
type memberStation struct{}

func (memberStation) Resolve(context.Context, stationops.Target) (string, error) {
	return "member", nil
}

// submitted keeps who the commands were recorded for.
type submitted struct{ actors []string }

func (s *submitted) Submit(_ context.Context, command stationops.Command, _ time.Time) (bool, error) {
	s.actors = append(s.actors, command.Actor)
	return true, nil
}

func TestStationOperatorCanaryRejectsOtherExistingSessions(t *testing.T) {
	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	store := newMemoryStore()
	server := NewServer(store, time.Hour, false, nil, nil)
	if err := server.ConfigureStationOperator(private); err != nil {
		t.Fatal(err)
	}
	server.RestrictStationOperator("canary")
	handler := server.Handler()
	for _, check := range []struct {
		id   string
		want int
	}{{"canary", http.StatusOK}, {"other-operator", http.StatusForbidden}} {
		store.users[check.id] = User{ID: check.id, Username: check.id, Role: roleRobotOperator}
		token := "session-" + check.id
		if err := store.CreateSession(t.Context(), Session{
			ID: tokenHash(token), UserID: check.id, ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/internal/authorize", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Original-Method", http.MethodGet)
		r.Header.Set("X-Original-URI", "/api/v1/station/summary")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != check.want || (w.Header().Get("X-IAM-Upstream") != "") != (check.want == http.StatusOK) {
			t.Errorf("station admission for %s returned %d, want %d", check.id, w.Code, check.want)
		}
	}
}
