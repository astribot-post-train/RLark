package camerarelay

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var testCredentials = credentialFile{
	ReaderUser: "reader", ReaderPassword: "reader-password",
	ControlUser: "control", ControlPassword: "control-password", SourceKey: "0123456789abcdef0123456789abcdef",
}

func setTestConfig(t *testing.T, origin string) {
	t.Helper()
	t.Setenv("RLARK_CAMERA_WHEP_ORIGIN", origin)
	t.Setenv("RLARK_CAMERA_WHEP_CONTROL_ORIGIN", origin)
	t.Setenv("RLARK_CAMERA_WHEP_NODES", "s1u-01")
	writeTestCredentials(t, testCredentials)
}

func writeTestCredentials(t *testing.T, credentials credentialFile) {
	t.Helper()
	data, _ := json.Marshal(credentials)
	path := t.TempDir() + "/camera-credentials.json"
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RLARK_CAMERA_CREDENTIAL_FILE", path)
}

func TestConfiguration(t *testing.T) {
	setTestConfig(t, "http://media.internal:8889")
	t.Run("disabled", func(t *testing.T) {
		t.Setenv("RLARK_CAMERA_WHEP_ORIGIN", "")
		if relay, err := New(nil, nil); err != nil || relay != nil {
			t.Fatalf("disabled WHEP: relay=%v err=%v", relay != nil, err)
		}
	})
	for _, tc := range []struct{ name, variable, value string }{
		{"empty node allowlist", "RLARK_CAMERA_WHEP_NODES", ""},
		{"empty node entry", "RLARK_CAMERA_WHEP_NODES", "s1u-01,"},
		{"duplicate node", "RLARK_CAMERA_WHEP_NODES", "s1u-01,s1u-01"},
		{"empty control origin", "RLARK_CAMERA_WHEP_CONTROL_ORIGIN", ""},
		{"no credential file", "RLARK_CAMERA_CREDENTIAL_FILE", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.variable, tc.value)
			if relay, err := New(nil, nil); err == nil || relay != nil {
				t.Fatalf("invalid WHEP config: relay=%v err=%v", relay != nil, err)
			}
		})
	}
	for name, change := range map[string]func(*credentialFile){
		"short source key":                   func(c *credentialFile) { c.SourceKey = strings.Repeat("k", 31) },
		"empty reader password":              func(c *credentialFile) { c.ReaderPassword = "" },
		"empty control password":             func(c *credentialFile) { c.ControlPassword = "" },
		"shared reader and control username": func(c *credentialFile) { c.ControlUser = "reader" },
	} {
		t.Run(name, func(t *testing.T) {
			credentials := testCredentials
			change(&credentials)
			writeTestCredentials(t, credentials)
			if relay, err := New(nil, nil); err == nil || relay != nil {
				t.Fatalf("invalid WHEP credentials: relay=%v err=%v", relay != nil, err)
			}
		})
	}
	if relay, err := New(nil, nil); err != nil || relay == nil || relay.Ready() {
		t.Fatalf("configured WHEP should start pending reconciliation: relay=%v err=%v", relay != nil, err)
	}
}

func TestSessionExpiry(t *testing.T) {
	var ended atomic.Bool
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			ended.Store(true)
			return
		}
		w.Header().Set("Content-Type", "application/sdp")
		w.Header().Set("Location", r.URL.Path+"/media-session")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "answer")
	}))
	t.Cleanup(media.Close)
	setTestConfig(t, media.URL)
	var leases atomic.Int32
	relay, err := New(nil, func(_ context.Context, _ *http.Client, method, _, _ string, _ []byte, _ map[string]string) (*http.Response, error) {
		if method == http.MethodPut {
			leases.Add(1)
		}
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	camera, source := Camera{Owner: "alice", Namespace: "rlark-robot", Node: "s1u-01", View: "head"}, Source{Agent: "robot", Pod: "video"}
	id, _, status := relay.Open(t.Context(), camera, source, []byte("offer"))
	session := relay.SessionOf(id, camera)
	if status != http.StatusCreated || session == nil {
		t.Fatalf("open: HTTP %d, session %v", status, session != nil)
	}
	renew := func() int {
		return session.Renew(t.Context(), func() (Source, bool) { return source, true })
	}
	if status := renew(); status != http.StatusNoContent {
		t.Fatalf("renewal: HTTP %d", status)
	}
	session.mu.Lock()
	remaining := time.Until(session.expires)
	session.expires = time.Now().Add(-time.Second)
	session.mu.Unlock()
	if remaining < sessionLease-time.Second || remaining > sessionLease {
		t.Fatalf("unexpected renewed lease: %s", remaining)
	}
	if status := renew(); status != http.StatusGone || leases.Load() != 2 {
		t.Fatalf("expired session: HTTP %d after %d source leases", status, leases.Load())
	}
	for deadline := time.Now().Add(6 * time.Second); relay.SessionOf(id, camera) != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the expired session was not reaped")
		}
	}
	if !ended.Load() {
		t.Fatal("the session was not ended at MediaMTX")
	}
}
