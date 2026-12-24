package containernode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRestoreLinksKeptStateAndIsRepeatable(t *testing.T) {
	m := &machine{cfg: Config{StateDirectory: t.TempDir()}, root: t.TempDir()}
	// What a fresh container may have: an empty directory, a link left elsewhere.
	if err := os.MkdirAll(filepath.Join(m.root, "etc/rlark/station"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.root, "opt/rlark"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/elsewhere", filepath.Join(m.root, "opt/rlark/bin")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := m.restore(); err != nil {
			t.Fatal(err)
		}
	}
	for link, kept := range map[string]string{"var/lib/station/wg": "wg", "etc/rlark/station": "station", "opt/rlark/bin": "bin",
		"etc/systemd/system/rlark-station-gateway.service.d": "unit.d"} {
		if target, err := os.Readlink(filepath.Join(m.root, link)); err != nil || target != filepath.Join(m.cfg.StateDirectory, kept) {
			t.Errorf("%s -> %q (%v)", link, target, err)
		}
	}
}

func TestTunnelAddressWaitsForTheInterface(t *testing.T) {
	address, err := (&machine{cfg: Config{TunnelInterface: "lo"}}).tunnelAddress(context.Background())
	if err != nil || address != "127.0.0.1" {
		t.Fatalf("lo: %q %v", address, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if _, err := (&machine{cfg: Config{TunnelInterface: "st-none0"}}).tunnelAddress(ctx); err == nil {
		t.Fatal("an interface that never comes gave an address")
	}
}

// stationAPI answers the CA, then "pending", then the given status and answer.
func stationAPI(t *testing.T, status int, answer string) (*httptest.Server, string) {
	var redeemed int
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/bootstrap/ca":
			_ = pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
		case "/v1/bootstrap/redeem":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"code":"the-code","public_key":"the-public-key"}` {
				t.Errorf("redeem request %s", body)
			}
			if redeemed++; redeemed == 1 {
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, `{"state":"pending","reason":"waiting for station-controller"}`)
				return
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, answer)
		}
	}))
	t.Cleanup(server.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	sum := sha256.Sum256(ca)
	return server, "sha256:" + hex.EncodeToString(sum[:])
}

func joiningMachine(t *testing.T, server *httptest.Server, hash string) *machine {
	state := t.TempDir()
	if err := os.MkdirAll(filepath.Join(state, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "station"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "bin/station-gateway"), []byte("#!/bin/sh\necho the-public-key\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return &machine{cfg: Config{NodeName: "gpu-1", ClusterID: "c1", StateDirectory: state, StationAPI: server.URL,
		AdmissionCode: "the-code", StationAPICAHash: hash}}
}

const readyAnswer = `{"state":"ready","cluster_id":"c1","node_name":"gpu-1","tunnel_address":"10.254.240.9","config":{"interface":"st-wg0"},
"join":{"api_server":"cp:6443","token":"abc.def","ca_cert_hash":"sha256:00"},"labels":"rlark.io/enabled=true","taints":"a=b:NoSchedule"}`

func TestJoinRedeemsOnceAndKeepsTheAnswer(t *testing.T) {
	server, hash := stationAPI(t, http.StatusOK, readyAnswer)
	m := joiningMachine(t, server, hash)
	joined, err := m.join(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if joined.TunnelAddress != "10.254.240.9" || joined.Join.APIServer != "cp:6443" || joined.Join.Token != "abc.def" || joined.Taints != "a=b:NoSchedule" || joined.Labels != "rlark.io/enabled=true" {
		t.Fatalf("joined %+v", joined)
	}
	station := filepath.Join(m.cfg.StateDirectory, "station")
	if document, _ := os.ReadFile(filepath.Join(station, "bootstrap.json")); string(document) != `{"interface":"st-wg0"}` {
		t.Errorf("bootstrap.json %s", document)
	}
	var pointer struct{ URL, CA string }
	if data, _ := os.ReadFile(filepath.Join(station, "station-api.json")); json.Unmarshal(data, &pointer) != nil || pointer.URL != server.URL || pointer.CA != "ca.crt" {
		t.Errorf("station-api.json %s", data)
	}
	if ca, _ := os.ReadFile(filepath.Join(station, "ca.crt")); !strings.Contains(string(ca), "BEGIN CERTIFICATE") {
		t.Errorf("ca.crt %s", ca)
	}
	// Without a client certificate the next start redeems again, for a fresh
	// token, and writes what it was given anew.
	if err := os.Remove(filepath.Join(station, "bootstrap.json")); err != nil {
		t.Fatal(err)
	}
	if again, err := m.join(context.Background()); err != nil || again != joined {
		t.Fatalf("redeemed again: %+v %v", again, err)
	}
	if _, err := os.Stat(filepath.Join(station, "bootstrap.json")); err != nil {
		t.Fatalf("not redeemed again: %v", err)
	}
	// With it, Station API and the code are not needed again.
	if err := os.MkdirAll(filepath.Join(m.cfg.StateDirectory, "pki"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.cfg.StateDirectory, "pki/kubelet-client-current.pem"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	server.Close()
	m.cfg.AdmissionCode = ""
	again, err := m.join(context.Background())
	if err != nil || again != joined {
		t.Fatalf("kept %+v %v", again, err)
	}
}

func TestJoinRefusals(t *testing.T) {
	server, hash := stationAPI(t, http.StatusGone, `{"state":"rejected","reason":"the code has expired"}`)
	if _, err := joiningMachine(t, server, hash).join(context.Background()); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("expired code: %v", err)
	}
	if _, err := joiningMachine(t, server, "sha256:00").join(context.Background()); err == nil || !strings.Contains(err.Error(), "stationAPICAHash") {
		t.Errorf("another CA: %v", err)
	}
	server, hash = stationAPI(t, http.StatusOK, strings.Replace(readyAnswer, `"gpu-1"`, `"gpu-2"`, 1))
	m := joiningMachine(t, server, hash)
	if _, err := m.join(context.Background()); err == nil || !strings.Contains(err.Error(), "gpu-2") {
		t.Errorf("code for another node: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.cfg.StateDirectory, "join.json")); err == nil {
		t.Error("a refused join was kept")
	}
	server, hash = stationAPI(t, http.StatusOK, `{"state":"ready","cluster_id":"c1","node_name":"gpu-1","control_plane":{"name":"cp"}}`)
	if _, err := joiningMachine(t, server, hash).join(context.Background()); err == nil || !strings.Contains(err.Error(), "control plane") {
		t.Errorf("code for a control plane: %v", err)
	}
	m.cfg.AdmissionCode = ""
	if _, err := m.join(context.Background()); err == nil {
		t.Error("joined without a code")
	}
}
