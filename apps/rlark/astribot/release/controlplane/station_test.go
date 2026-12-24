package controlplane

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
)

// Station says whether it is ready on its own readiness endpoints, Station API's verified with its CA.
func TestStationServicesReady(t *testing.T) {
	ready := true
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" || !ready {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(filepath.Join(dir, "ca.crt"), ca, 0o600); err != nil {
		t.Fatal(err)
	}
	station := &StationServices{Dir: dir, URL: server.URL}
	if err := station.Ready(context.Background(), StationAPI); err != nil {
		t.Error(err)
	}
	ready = false
	if err := station.Ready(context.Background(), StationAPI); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("not ready: %v", err)
	}
}

// The installer is taken out of the artifact's layer as it lies in the registry and lies where the compose file names it,
// by the artifact; one that is there already is not read from the registry again.
func TestStationServicesLayDownTheArtifactsBundle(t *testing.T) {
	var layer bytes.Buffer
	compressed := gzip.NewWriter(&layer)
	archive := tar.NewWriter(compressed)
	for name, content := range map[string]string{"Dockerfile": "FROM scratch", "install-v1.33.13-2b1e626.bundle.tar": "the bundle"} {
		_ = archive.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(content)), Typeflag: tar.TypeReg})
		_, _ = archive.Write([]byte(content))
	}
	_ = archive.Close()
	_ = compressed.Close()
	layerDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(layer.Bytes()))
	manifest := fmt.Sprintf(`{"schemaVersion":2,"layers":[{"digest":%q}]}`, layerDigest)
	manifestDigest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest)))
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/v2/rlark/staging-artifact/manifests/" + manifestDigest:
			_, _ = w.Write([]byte(manifest))
		case "/v2/rlark/staging-artifact/blobs/" + layerDigest:
			_, _ = w.Write(layer.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "https://")
	dir := t.TempDir()
	client, err := registry.NewClient(context.Background(), host, registry.Access{Address: server.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	client.HTTP = server.Client()
	b := &StationServices{Dir: dir, Registry: client}
	artifact := host + "/rlark/staging-artifact@" + manifestDigest
	sum, err := b.Put(context.Background(), artifact)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, artifact))
	if err != nil || string(data) != "the bundle" || sum != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("laid down %q %s: %v", data, sum, err)
	}
	before := requests
	if again, err := b.Put(context.Background(), artifact); err != nil || again != sum || requests != before {
		t.Fatalf("again: %s %v after %d requests", again, err, requests-before)
	}
	entries, _ := os.ReadDir(filepath.Dir(filepath.Join(dir, artifact)))
	if len(entries) != 1 {
		t.Fatalf("the directory holds %v", entries)
	}
}
