package stationagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

const testPublicKey = "Rpk1Y6lpJXIGOdNcgLMYs0J6mBG+67d85HVJs+upaR4="

func TestAgentEnrollsPublicKeyAndStoresComputedConfiguration(t *testing.T) {
	config := `{"interface":"st-wg0","address":"10.254.240.6/32","listenPort":51820,"mtu":1380,"peers":[],"routes":[]}`
	digest := sha256.Sum256([]byte(config))
	answer := stationidentity.NetworkEnrollmentAnswer{State: "pending"}
	status := http.StatusOK
	var requests []stationidentity.NetworkEnrollmentRequest
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/network/enrollments" || r.Header.Get("Authorization") != "Bearer pod-token" {
			t.Errorf("unexpected request: %s %s %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		var request stationidentity.NetworkEnrollmentRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode enrollment: %v", err)
		}
		requests = append(requests, request)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(answer)
	}))
	defer server.Close()
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	target := filepath.Join(t.TempDir(), "config.json")
	agent, err := newAgent(Config{
		APIURL: server.URL, ClusterID: "cluster-a", TokenFile: "token", CAFile: "ca", Interval: 30 * time.Second, RequestLimit: 2 * time.Second,
		NetworkIdentityFile: "identity", NetworkConfigFile: target,
	}, func(path string) ([]byte, error) {
		switch path {
		case "token":
			return []byte("pod-token\n"), nil
		case "ca":
			return certPEM, nil
		case "identity":
			return []byte(`{"publicKey":"` + testPublicKey + `"}`), nil
		}
		return nil, errors.New("unexpected file")
	}, time.Now)
	if err != nil {
		t.Fatal(err)
	}

	if state, err := agent.Enroll(context.Background()); err != nil || state != "pending" {
		t.Fatalf("pending enrollment: %q, %v", state, err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a pending enrollment must not write a configuration")
	}
	if len(requests) != 1 || requests[0].ClusterID != "cluster-a" || requests[0].PublicKey != testPublicKey || len(requests[0].Addresses) != 1 || requests[0].Addresses[0] != "127.0.0.1" {
		t.Fatalf("request %+v", requests)
	}

	answer = stationidentity.NetworkEnrollmentAnswer{State: "enrolled", Config: json.RawMessage(config), ConfigHash: hex.EncodeToString(digest[:])}
	if state, err := agent.Enroll(context.Background()); err != nil || state != "enrolled" {
		t.Fatalf("enrolled: %q, %v", state, err)
	}
	if stored, err := os.ReadFile(target); err != nil || string(stored) != config {
		t.Fatalf("stored %q, %v", stored, err)
	}

	// Anything but a verified enrolled answer keeps the last configuration.
	answer.ConfigHash = "0000"
	if _, err := agent.Enroll(context.Background()); err == nil {
		t.Fatal("accepted a configuration that does not match its hash")
	}
	answer = stationidentity.NetworkEnrollmentAnswer{State: "rejected", Reason: "retired"}
	if state, err := agent.Enroll(context.Background()); err != nil || state != "rejected" {
		t.Fatalf("rejected: %q, %v", state, err)
	}
	status = http.StatusServiceUnavailable
	if _, err := agent.Enroll(context.Background()); err == nil {
		t.Fatal("an unavailable API is an error")
	}
	status = http.StatusConflict
	if state, err := agent.Enroll(context.Background()); err != nil || state != "pending" {
		t.Fatalf("unbound Station: %q, %v", state, err)
	}
	if stored, err := os.ReadFile(target); err != nil || string(stored) != config {
		t.Fatalf("the last good configuration was lost: %q, %v", stored, err)
	}
}

func TestAgentProbesEveryConfiguredPeerThroughTheTunnel(t *testing.T) {
	target := filepath.Join(t.TempDir(), "config.json")
	config := `{"interface":"st-wg0","address":"10.254.240.3/32","listenPort":51820,"mtu":1380,"peers":[` +
		`{"publicKey":"a","allowedIPs":["10.254.240.1/32","10.254.240.0/24"]},{"publicKey":"b","allowedIPs":["10.254.240.2/32","10.0.2.57/32"]}],"routes":[]}`
	agent, err := newAgent(Config{
		APIURL: "https://station.example", ClusterID: "c", TokenFile: "token", Interval: 30 * time.Second, RequestLimit: 2 * time.Second,
		ProbeAddress: ":18082", NetworkConfigFile: target,
	}, readTokenOrCA, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if probes := agent.probePeers(context.Background()); probes != nil {
		t.Fatalf("a node without a computed configuration reports no probes: %v", probes)
	}
	if err := os.WriteFile(target, []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	agent.probe = func(_ context.Context, address string) (time.Duration, *time.Duration, error) {
		if address == "10.254.240.1:18082" {
			response := 250 * time.Microsecond
			return time.Millisecond, &response, nil
		}
		return 0, nil, errors.New("no route to host")
	}
	probes := agent.probePeers(context.Background())
	if len(probes) != 2 || probes[0].Target != "10.254.240.1" || !probes[0].OK || probes[0].RTTMillis == nil || probes[0].Via != "st-wg0" ||
		probes[1].Target != "10.254.240.2" || probes[1].OK || probes[1].RTTMillis != nil {
		t.Fatalf("probes %+v", probes)
	}
	if probes[0].ResponseMicros == nil || *probes[0].ResponseMicros != 250 || probes[1].ResponseMicros != nil {
		t.Fatalf("peer response timing lost: %+v", probes)
	}
	if err := (stationidentity.Observation{Probes: probes, Agent: v1alpha1.AgentProgram{Digest: hex.EncodeToString(make([]byte, 32))}}).Validate(time.Now()); err != nil {
		t.Fatal(err)
	}
}

// A node whose report station-api refuses still asks for its network.
func TestAgentEnrollsWhenItsReportIsRefused(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var paths []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/v1/network/enrollments" {
			_ = json.NewEncoder(w).Encode(stationidentity.NetworkEnrollmentAnswer{State: "pending"})
			cancel()
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free.Close()
	agent, err := newAgent(Config{
		APIURL: server.URL, ClusterID: "cluster-a", TokenFile: "token", CAFile: "ca", Interval: 30 * time.Second, RequestLimit: 2 * time.Second,
		ProbeAddress: free.Addr().String(), NetworkIdentityFile: "identity", NetworkConfigFile: filepath.Join(t.TempDir(), "config.json"),
	}, func(path string) ([]byte, error) {
		switch path {
		case "token":
			return []byte("pod-token\n"), nil
		case "ca":
			return certPEM, nil
		case "identity":
			return []byte(`{"publicKey":"` + testPublicKey + `"}`), nil
		}
		return nil, errors.New("unexpected file")
	}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] != "/v1/observations" || paths[1] != "/v1/network/enrollments" {
		t.Fatalf("requests %v", paths)
	}
	recorder := httptest.NewRecorder()
	agent.probeHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recorder.Code == http.StatusOK {
		t.Fatal("an agent whose report was refused is ready")
	}
}

// A report does not wait for the peer probes: the first one after a start goes without any, and the round it
// started goes with the next.
func TestAgentReportsWithoutWaitingForPeerProbes(t *testing.T) {
	target := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(target, []byte(`{"interface":"st-wg0","peers":[{"publicKey":"a","allowedIPs":["10.254.240.1/32"]}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	agent, err := newAgent(Config{
		APIURL: "https://station.example", ClusterID: "c", TokenFile: "token", Interval: 30 * time.Second, RequestLimit: 2 * time.Second,
		ProbeAddress: ":18082", NetworkConfigFile: target,
	}, readTokenOrCA, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	agent.observe = func() (stationidentity.Observation, error) { return stationidentity.Observation{}, nil }
	release := make(chan struct{})
	agent.probe = func(context.Context, string) (time.Duration, *time.Duration, error) {
		<-release
		return time.Millisecond, nil, nil
	}
	var reported []stationidentity.ObservationRequest
	agent.post = func(_ context.Context, _ string, body []byte) (int, []byte, error) {
		var request stationidentity.ObservationRequest
		if err := json.Unmarshal(body, &request); err != nil {
			t.Fatal(err)
		}
		reported = append(reported, request)
		return http.StatusAccepted, nil, nil
	}
	// The probe is held until after the first report: had the report waited for it, this would not return.
	if err := agent.Report(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(release)
	for probing := true; probing; time.Sleep(time.Millisecond) {
		agent.mu.RLock()
		probing = agent.probing
		agent.mu.RUnlock()
	}
	if err := agent.Report(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(reported[0].Observation.Probes) != 0 {
		t.Fatalf("the first report waited for probes: %+v", reported[0].Observation.Probes)
	}
	if probes := reported[1].Observation.Probes; len(probes) != 1 || probes[0].Target != "10.254.240.1" || !probes[0].OK {
		t.Fatalf("the next report lacks the finished round: %+v", probes)
	}
}
