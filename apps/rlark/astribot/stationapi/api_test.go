package stationapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"golang.org/x/time/rate"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	ktesting "k8s.io/client-go/testing"
)

type testRegistry struct {
	readers map[string]stationidentity.IdentityReader
	err     error
}

func (r testRegistry) Reader(_ context.Context, id string) (stationidentity.IdentityReader, error) {
	if r.err != nil {
		return nil, r.err
	}
	reader := r.readers[id]
	if reader == nil {
		return nil, stationidentity.ErrClusterNotRegistered
	}
	return reader, nil
}

func apiRequest(handler http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

// testAgent is the station-agent every report states.
var testAgent = `"agent":{"digest":"` + strings.Repeat("cd", 32) + `"}`

func TestHTTPObservationAuthenticatesAndReturnsGenericFailures(t *testing.T) {
	reader := &fakeReader{evidence: validEvidence()}
	client := testDynamicClient(testCluster("c", "agent-c"))
	now := time.Unix(2000, 0)
	api := &API{Registry: testRegistry{readers: map[string]stationidentity.IdentityReader{"c": reader}}, Observations: testObservationSink(client, func() time.Time { return now }), ObservationLimiter: &NodeLimiter{Rate: rate.Inf}, Now: func() time.Time { return now }}
	body := `{"cluster_id":"c","observation":{` + testAgent + `,"wireguard":{"interface":"st-wg0"},"probes":[{"target":"nas:445","ok":true}]}}`
	if w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", body, ""); w.Code != 401 {
		t.Fatalf("missing auth status=%d", w.Code)
	}
	if w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", body, "token"); w.Code != 202 {
		t.Fatalf("valid status=%d body=%s", w.Code, w.Body.String())
	}
	stored, err := typedobject.Get[v1alpha1.NetworkEnrollment](t.Context(), client.Resource(stationresource.NetworkEnrollmentGVR).Namespace("agent-c"), "node")
	if err != nil {
		t.Fatal(err)
	}
	if reported := stored.Status.Observation; reported.NodeUID != "n" || reported.Wireguard.Interface != "st-wg0" {
		t.Fatal("stored observation was not attributed to validated subject")
	}
	if w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", `{"cluster_id":"c","unexpected":true}`, "token"); w.Code != 400 {
		t.Fatalf("unknown field status=%d", w.Code)
	}
	for _, invalid := range []string{
		`{"cluster_id":"c","observation":{` + testAgent + `,"wireguard":{}}}`,
		`{"cluster_id":"c","observation":{` + testAgent + `,"wireguard":{"interface":"st-wg0","privateKey":"secret"}}}`,
		`{"cluster_id":"c","observation":{` + testAgent + `,"wireguard":{"interface":"st-wg0","publicKey":"not-a-wireguard-key"}}}`,
		`{"cluster_id":"c","observation":{` + testAgent + `,"wireguard":{"interface":"st-wg0","peers":[{"name":"peer","receivedBytes":-1}]}}}`,
		`{"cluster_id":"c","observation":{` + testAgent + `,"wireguard":{"interface":"st-wg0","addresses":["10.0.0.1/32","10.0.0.1/32"]}}}`,
	} {
		if w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", invalid, "token"); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid observation accepted: status=%d body=%s", w.Code, w.Body.String())
		}
	}
	for _, malformed := range []string{body + ` {}`, strings.Repeat(" ", 1<<20) + body} {
		if w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", malformed, "token"); w.Code != http.StatusBadRequest {
			t.Fatalf("malformed or oversized request status=%d", w.Code)
		}
	}
	badType := httptest.NewRequest(http.MethodPost, "/v1/observations", strings.NewReader(body))
	badType.Header.Set("Content-Type", "text/plain")
	badType.Header.Set("Authorization", "Bearer token")
	badTypeResponse := httptest.NewRecorder()
	api.Handler().ServeHTTP(badTypeResponse, badType)
	if badTypeResponse.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("content type status=%d", badTypeResponse.Code)
	}
	api.Registry = testRegistry{err: errors.New("secret cluster configuration")}
	w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", body, "token")
	if w.Code != 503 || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("registry failure leaked or wrong status: %d %s", w.Code, w.Body.String())
	}
	api.Registry = testRegistry{readers: map[string]stationidentity.IdentityReader{"c": reader}}
	reader.err = stationidentity.ErrIdentityUnavailable
	if w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", body, "token"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("identity dependency failure status=%d body=%s", w.Code, w.Body.String())
	}
	reader.err = errors.New("invalid bearer token")
	if w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", body, "token"); w.Code != http.StatusUnauthorized {
		t.Fatalf("invalid identity status=%d body=%s", w.Code, w.Body.String())
	}
}

// logged is what the request makes Station API log.
func logged(t *testing.T, api *API, method, path, body, token string) string {
	t.Helper()
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	apiRequest(api.Handler(), method, path, body, token)
	return out.String()
}

func TestARefusedJoinCodeIsNotLogged(t *testing.T) {
	api := &API{Bootstrap: &Bootstrap{Management: testDynamicClient()}}
	for path, shown := range map[string]string{"/b/abcdefgh2345/uplink": "/b/***/uplink", "/b/abcdefgh2345": "/b/***"} {
		if line := logged(t, api, http.MethodPost, path, "", ""); strings.Contains(line, "abcdefgh2345") || !strings.Contains(line, "POST "+shown+" from") {
			t.Fatalf("%s is logged as %q", path, line)
		}
	}
}

func TestTheCauseOfAGenericRefusalIsLogged(t *testing.T) {
	reader := &fakeReader{evidence: validEvidence()}
	refusing := func(verb string) dynamic.Interface {
		client := testDynamicClient(testCluster("c", "agent-c"))
		client.PrependReactor(verb, "networkenrollments", func(ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New(verb + " refused")
		})
		return client
	}
	api := &API{Now: time.Now, Observations: testObservationSink(refusing("patch"), time.Now), ObservationLimiter: &NodeLimiter{Rate: rate.Inf},
		Enrollments: &KubernetesNetworkEnroller{Client: refusing("get")}, EnrollmentLimiter: &NodeLimiter{Rate: rate.Inf}}
	registered := testRegistry{readers: map[string]stationidentity.IdentityReader{"c": reader}}
	observation := `{"cluster_id":"c","observation":{` + testAgent + `}}`
	enrollment := `{"cluster_id":"c","public_key":"` + testPublicKey + `"}`
	for _, test := range []struct {
		registry            testRegistry
		identity            error
		path, body, logLine string
	}{
		{registered, nil, "/v1/observations", observation, "observation of c/node: patch the observation of NetworkEnrollment: patch refused"},
		{registered, nil, "/v1/network/enrollments", enrollment, "network enrollment of c/node: read NetworkEnrollment: get refused"},
		{testRegistry{err: errors.New("credential incomplete")}, nil, "/v1/observations", observation, `identity for cluster "c": identity verification unavailable: credential incomplete`},
		{registered, errors.New("review rejected"), "/v1/network/enrollments", enrollment, `identity for cluster "c": review rejected`},
	} {
		api.Registry, reader.err = test.registry, test.identity
		if out := logged(t, api, http.MethodPost, test.path, test.body, "token"); !strings.Contains(out, test.logLine) {
			t.Errorf("logged %q, not %q", out, test.logLine)
		}
	}
}

func TestHTTPReadinessIsSeparateFromLiveness(t *testing.T) {
	api := &API{Ready: func(context.Context) error { return errors.New("private dependency detail") }}
	if got := apiRequest(api.Handler(), http.MethodGet, "/healthz", "", ""); got.Code != http.StatusOK {
		t.Fatalf("health status=%d", got.Code)
	}
	if got := apiRequest(api.Handler(), http.MethodGet, "/readyz", "", ""); got.Code != http.StatusServiceUnavailable || strings.Contains(got.Body.String(), "private dependency detail") {
		t.Fatalf("dependency failure leaked or wrong readiness status: %d %s", got.Code, got.Body.String())
	}
	api.Ready = func(context.Context) error { return nil }
	if got := apiRequest(api.Handler(), http.MethodGet, "/readyz", "", ""); got.Code != http.StatusOK {
		t.Fatalf("ready status=%d", got.Code)
	}
}

func TestHTTPObservationRateLimitRunsAfterIdentityAndBeforePersistence(t *testing.T) {
	reader := &fakeReader{evidence: validEvidence()}
	client := testDynamicClient(testCluster("c", "agent-c"))
	limiter := &NodeLimiter{Rate: 1, Burst: 1}
	now := time.Unix(5000, 0)
	api := &API{
		Registry:     testRegistry{readers: map[string]stationidentity.IdentityReader{"c": reader}},
		Observations: testObservationSink(client, time.Now), ObservationLimiter: limiter, Now: func() time.Time { return now },
	}
	body := `{"cluster_id":"c","observation":{` + testAgent + `}}`
	if got := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", body, "token"); got.Code != http.StatusAccepted {
		t.Fatalf("initial observation status=%d %s", got.Code, got.Body.String())
	}
	client.ClearActions()
	limited := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", body, "token")
	if limited.Code != http.StatusTooManyRequests || limited.Header().Get("Retry-After") != "1" {
		t.Fatalf("limited response=%d retry-after=%q", limited.Code, limited.Header().Get("Retry-After"))
	}
	if len(client.Actions()) != 0 {
		t.Fatalf("rate-limited observation reached the records: %v", client.Actions())
	}
	now = now.Add(time.Second)
	if got := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", body, "token"); got.Code != http.StatusAccepted {
		t.Fatalf("observation was not allowed after refill: %d %s", got.Code, got.Body.String())
	}
}

func TestWireguardPeerObservationValidation(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	key, other := "bGVhZi1rZXktbGVhZi1rZXktbGVhZi1rZXktbGVhZi0=", "bW92ZWQta2V5LW1vdmVkLWtleS1tb3ZlZC1rZXktbW8="
	many := make([]string, stationidentity.WireguardObservationPeers+1)
	for i := range many {
		many[i] = `{"publicKey":"` + base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "%032d", i)) + `"}`
	}
	tests := []struct {
		name, peers string
		valid       bool
	}{
		{"no peers", ``, true},
		{"key, handshake and counters", `{"publicKey":"` + key + `","latestHandshake":"2026-11-14T12:00:50Z","receivedBytes":148,"sentBytes":92},{"publicKey":"` + other + `"}`, true},
		{"as many as allowed", strings.Join(many[1:], ","), true},
		{"too many", strings.Join(many, ","), false},
		{"a name the node chose", `{"publicKey":"` + key + `","name":"robot-01/s1u-01-x86"}`, false},
		{"no key", `{"receivedBytes":148}`, false},
		{"not a key", `{"publicKey":"c2hvcnQ="}`, false},
		{"the same key twice", `{"publicKey":"` + key + `"},{"publicKey":"` + key + `"}`, false},
		{"negative received", `{"publicKey":"` + key + `","receivedBytes":-1}`, false},
		{"negative sent", `{"publicKey":"` + key + `","sentBytes":-1}`, false},
		{"handshake in the future", `{"publicKey":"` + key + `","latestHandshake":"2026-11-14T12:01:01Z"}`, false},
		{"an endpoint", `{"publicKey":"` + key + `","endpoint":"203.0.113.7:40000"}`, false},
	}
	clock := func() time.Time { return now }
	api := &API{Registry: testRegistry{readers: map[string]stationidentity.IdentityReader{"c": &fakeReader{evidence: validEvidence()}}},
		Observations: testObservationSink(testDynamicClient(testCluster("c", "agent-c")), clock), ObservationLimiter: &NodeLimiter{Rate: rate.Inf}, Now: clock}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"interface":"st-wg0"}`
			if tc.peers != "" {
				raw = `{"interface":"st-wg0","peers":[` + tc.peers + `]}`
			}
			want := http.StatusBadRequest
			if tc.valid {
				want = http.StatusAccepted
			}
			if w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", `{"cluster_id":"c","observation":{`+testAgent+`,"wireguard":`+raw+`}}`, "token"); w.Code != want {
				t.Fatalf("status = %d %s, want %d", w.Code, w.Body.String(), want)
			}
		})
	}
}

func TestProgramObservationValidation(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	for name, tc := range map[string]struct {
		observation stationidentity.Observation
		valid       bool
	}{
		"an agent without a gateway":     {stationidentity.Observation{Agent: v1alpha1.AgentProgram{Digest: digest}}, true},
		"a gateway and an agent":         {stationidentity.Observation{Gateway: &nodeapi.GatewayProgram{DocumentLevel: 1, Digest: digest}, Agent: v1alpha1.AgentProgram{Digest: digest}}, true},
		"no agent":                       {stationidentity.Observation{}, false},
		"a gateway without a level":      {stationidentity.Observation{Gateway: &nodeapi.GatewayProgram{Digest: digest}, Agent: v1alpha1.AgentProgram{Digest: digest}}, false},
		"a gateway without a digest":     {stationidentity.Observation{Gateway: &nodeapi.GatewayProgram{DocumentLevel: 1}, Agent: v1alpha1.AgentProgram{Digest: digest}}, false},
		"a gateway digest that is a tag": {stationidentity.Observation{Gateway: &nodeapi.GatewayProgram{DocumentLevel: 1, Digest: "v0.4.0"}, Agent: v1alpha1.AgentProgram{Digest: digest}}, false},
		"a digest in upper case":         {stationidentity.Observation{Agent: v1alpha1.AgentProgram{Digest: strings.ToUpper(digest)}}, false},
		"a digest with a line after it":  {stationidentity.Observation{Agent: v1alpha1.AgentProgram{Digest: digest + "\n"}}, false},
	} {
		if err := tc.observation.Validate(time.Now()); (err == nil) != tc.valid {
			t.Errorf("%s: error = %v, want valid = %v", name, err, tc.valid)
		}
	}
	api := &API{Registry: testRegistry{readers: map[string]stationidentity.IdentityReader{"c": &fakeReader{evidence: validEvidence()}}}, ObservationLimiter: &NodeLimiter{Rate: rate.Inf}, Now: time.Now}
	if w := apiRequest(api.Handler(), http.MethodPost, "/v1/observations", `{"cluster_id":"c","observation":{"gateway":{"documentLevel":1,"digest":"`+digest+`","image":"x"}}}`, "token"); w.Code != http.StatusBadRequest {
		t.Fatalf("a field the gateway does not state was accepted: %d", w.Code)
	}
}

type fakeReader struct {
	evidence stationidentity.Evidence
	err      error
}

func (f *fakeReader) Authenticate(context.Context, string) (stationidentity.Evidence, error) {
	return f.evidence, f.err
}

func (f *fakeReader) CurrentNodeUID(context.Context, string) (string, error) {
	return f.evidence.NodeUID, f.err
}

func validEvidence() stationidentity.Evidence {
	return stationidentity.Evidence{ClusterID: "c", NodeName: "node", NodeUID: "n"}
}

func TestHTTPRefusesWhatNoRouteAnswers(t *testing.T) {
	handler := (&API{}).Handler()
	for _, test := range []struct {
		method, path, token string
		status              int
	}{
		{http.MethodGet, "/v1/observations", "token", http.StatusMethodNotAllowed},
		{http.MethodGet, "/unknown", "token", http.StatusMethodNotAllowed},
		{http.MethodPost, "/unknown", "", http.StatusUnauthorized},
		{http.MethodPost, "/unknown", "token", http.StatusNotFound},
		{http.MethodPost, "/b/abcdefgh2345", "", http.StatusNotFound},
		{http.MethodGet, "/v1/bootstrap/redeem", "", http.StatusNotFound},
	} {
		w := apiRequest(handler, test.method, test.path, "", test.token)
		if w.Code != test.status || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: status %d, headers %v, want %d", test.method, test.path, w.Code, w.Header(), test.status)
		}
	}
}
