package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestNewHTTPGatewayClientValidation(t *testing.T) {
	for _, bad := range []string{"", "ftp://example.com", "https://example.com?a=1", "https://example.com#frag", "not-a-url"} {
		if _, err := NewHTTPGatewayClient(bad, "tok", nil); err == nil {
			t.Errorf("expected error for invalid URL %q", bad)
		}
	}
}

func TestHTTPGatewayClientRoutesAndBearerForwarding(t *testing.T) {
	type captured struct {
		method string
		path   string
		query  string
		auth   string
		body   string
	}
	var calls []captured

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, captured{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.RawQuery,
			auth:   r.Header.Get("Authorization"),
			body:   string(body),
		})
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == nodesAPIPath:
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"s1u-1","namespace":"agent-a"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == nodesAPIPath+"/s1u-1":
			_, _ = w.Write([]byte(`{"metadata":{"name":"s1u-1","namespace":"agent-a","labels":{"rlark.io/calibrated":"2026-12-30"}}}`))
		case r.Method == http.MethodPost && r.URL.Path == jobsAPIPath:
			_, _ = w.Write([]byte(`{"metadata":{"name":"agentsim-s1","labels":{"rlark.io/workload":"agentsim"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == jobsAPIPath+"/agentsim-s1":
			_, _ = w.Write([]byte(`{"metadata":{"name":"agentsim-s1","labels":{"rlark.io/workload":"agentsim"}},"status":{"phase":"Running"}}`))
		case r.Method == http.MethodPatch && r.URL.Path == jobsAPIPath+"/agentsim-s1":
			_, _ = w.Write([]byte(`{"metadata":{"name":"agentsim-s1","labels":{"rlark.io/workload":"agentsim"}},"spec":{"suspended":true}}`))
		default:
			http.Error(w, "unexpected route", http.StatusNotFound)
		}
	}))
	defer ts.Close()

	client, err := NewHTTPGatewayClient(ts.URL+"/", "static-token", nil)
	if err != nil {
		t.Fatalf("NewHTTPGatewayClient: %v", err)
	}
	ctx := t.Context()

	if nodes, err := client.ListNodes(ctx, "agent-a"); err != nil || len(nodes) != 1 {
		t.Fatalf("ListNodes: nodes=%d err=%v", len(nodes), err)
	}
	ctxOverride := WithBearerToken(ctx, "req-token")
	if node, err := client.GetNode(ctxOverride, "agent-a", "s1u-1"); err != nil || node.Labels[CalibratedLabel] != "2026-12-30" {
		t.Fatalf("GetNode: node=%+v err=%v", node, err)
	}
	job, err := BuildAgentSimJob(SubmitJobRequest{
		Mode: ModeInteractive, RobotType: "s1u", SDKVersion: "v1", SessionID: "s1",
	}, nil)
	if err != nil {
		t.Fatalf("BuildAgentSimJob: %v", err)
	}
	if _, err := client.CreateJob(ctx, job); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	if got, err := client.GetJob(ctx, "agentsim-s1"); err != nil || got.Status.Phase != rlarkv1alpha1.JobPhaseRunning {
		t.Fatalf("GetJob: got=%+v err=%v", got, err)
	}
	if stopped, err := client.SuspendJob(ctxOverride, "agentsim-s1"); err != nil || !stopped.Spec.Suspended {
		t.Fatalf("SuspendJob: stopped=%+v err=%v", stopped, err)
	}

	if len(calls) != 5 {
		t.Fatalf("expected 5 calls, got %d", len(calls))
	}
	if calls[0].method != "GET" || calls[0].path != nodesAPIPath || calls[0].query != "namespace=agent-a" || calls[0].auth != "Bearer static-token" {
		t.Errorf("call 0 mismatch: %+v", calls[0])
	}
	if calls[1].method != "GET" || calls[1].path != nodesAPIPath+"/s1u-1" || calls[1].query != "namespace=agent-a" || calls[1].auth != "Bearer req-token" {
		t.Errorf("call 1 mismatch: %+v", calls[1])
	}
	if calls[2].method != "POST" || calls[2].path != jobsAPIPath || calls[2].auth != "Bearer static-token" {
		t.Errorf("call 2 mismatch: %+v", calls[2])
	}
	if calls[3].method != "GET" || calls[3].path != jobsAPIPath+"/agentsim-s1" {
		t.Errorf("call 3 mismatch: %+v", calls[3])
	}
	var patch map[string]any
	_ = json.Unmarshal([]byte(calls[4].body), &patch)
	spec, _ := patch["spec"].(map[string]any)
	if calls[4].method != "PATCH" || calls[4].path != jobsAPIPath+"/agentsim-s1" || spec["suspended"] != true || calls[4].auth != "Bearer req-token" {
		t.Errorf("call 4 mismatch: %+v", calls[4])
	}
}

func TestHTTPGatewayClientErrorPropagationAndRedirects(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case jobsAPIPath + "/forbidden":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"rbac denied"}`))
		case jobsAPIPath + "/redir":
			http.Redirect(w, r, "/login", http.StatusFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		}
	}))
	defer ts.Close()

	client, err := NewHTTPGatewayClient(ts.URL, "secret-token", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.GetJob(context.Background(), "forbidden")
	var gwErr *GatewayError
	if !errors.As(err, &gwErr) || gwErr.StatusCode != http.StatusForbidden || !strings.Contains(gwErr.Message, "rbac denied") {
		t.Fatalf("expected 403 GatewayError, got %v", err)
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaked bearer token: %v", err)
	}

	_, err = client.GetJob(context.Background(), "redir")
	if !errors.As(err, &gwErr) || gwErr.StatusCode != http.StatusFound {
		t.Fatalf("expected redirect refusal as 302 GatewayError, got %v", err)
	}

	if _, err := client.GetJob(t.Context(), "../evil"); err == nil {
		t.Fatal("expected traversal job name to be rejected")
	}
	if _, err := client.GetNode(t.Context(), "", "n1"); err == nil {
		t.Fatal("expected empty namespace to be rejected")
	}
}
