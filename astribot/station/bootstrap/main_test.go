package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// TestMain lets the scripts under test call this program itself: with AS_STATION_BOOTSTRAP it is station-bootstrap.
func TestMain(m *testing.M) {
	if os.Getenv("AS_STATION_BOOTSTRAP") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// A machine that waits for its admission bears a Station API that cannot answer for a moment.
func TestRedeemBearsAPassingFailure(t *testing.T) {
	answers := []func(http.ResponseWriter){
		func(w http.ResponseWriter) {
			http.Error(w, `{"error":"bootstrap storage unavailable"}`, http.StatusServiceUnavailable)
		},
		func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"state":"ready","node_name":"n1"}`)) },
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		answer := answers[0]
		answers = answers[1:]
		answer(w)
	}))
	defer server.Close()
	if granted := redeem(server.Client(), server.URL, "code", "key"); granted.NodeName != "n1" {
		t.Fatalf("admitted as %q", granted.NodeName)
	}
}
