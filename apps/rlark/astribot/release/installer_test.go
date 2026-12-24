package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
)

const newInstaller = "registry.rlark.internal:5443/rlark/staging-artifact@sha256:bbbbbbbbbbbb00000000000000000000000000000000000000000000000000b1"

// The environment's installer is laid down before Station API is started on it, and Station API serves it before the
// stage is done; a site that has it writes nothing, and is still asked what it serves.
func TestApplyLaysDownTheEnvironmentsInstaller(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	release.Images["installer-"+environment.Name] = newInstaller
	desired := environment.Desired(release, testClusters)
	desired.Compose = environment.Compose(Tree{Compose: s.compose.File}, release)
	var out bytes.Buffer
	run := newRun(t, s, environment, desired, &out)
	if err := run.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !slices.Equal(s.put, []string{newInstaller}) || s.compose.Variables[installerVariable] != newInstaller ||
		!strings.Contains(out.String(), "station-api: installer "+short(newInstaller)+", SHA-256 "+installerSum(newInstaller)) {
		t.Fatalf("laid down %v, the values %v\n%s", s.put, s.compose.Variables, out.String())
	}
	out.Reset()
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err != nil || !slices.Equal(s.put, []string{newInstaller, newInstaller}) {
		t.Fatalf("a second run: %v, laid down %v\n%s", err, s.put, out.String())
	}

	// A Station API that serves another installer than the one laid down does not settle.
	release.Images["installer-"+environment.Name] = strings.Replace(newInstaller, "b1", "b2", 1)
	desired.Compose = environment.Compose(Tree{Compose: s.compose.File}, release)
	// Nor does it in the run after, which finds the service itself as stated.
	for range 2 {
		stale := newRun(t, s, environment, desired, &out)
		stale.Site.Station = staleStation{s}
		var stopped *StageError
		if err := stale.Apply(context.Background()); !errors.As(err, &stopped) || stopped.Stage != "station-api" || !strings.Contains(stopped.Reading, "serves an installer of SHA-256") {
			t.Fatalf("a stale installer: %v", err)
		}
	}
}

// The site's registry holds the release's images and the base the installer is built over, not the installer.
func TestSiteImagesAreWithoutTheInstaller(t *testing.T) {
	_, environment, release := writeFiles(t)
	environment.Installer.Base = strings.Replace(newInstaller, "b1", "b0", 1)
	without := environment.SiteImages(release)
	release.Images["installer-"+environment.Name] = newInstaller
	if images := environment.SiteImages(release); !slices.Equal(images, without) || !slices.Contains(images, environment.Installer.Base) || !slices.Contains(images, newRobot) {
		t.Errorf("the site's images: %v", images)
	}
	if release.Images["installer-"+environment.Name] != newInstaller {
		t.Error("the release lost its installer")
	}
}

// staleStation serves the installer the site had.
type staleStation struct{ *fakeSite }

func (staleStation) Served(context.Context) (string, error) { return installerSum(newInstaller), nil }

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
	if err := station.Ready(context.Background(), stationAPI); err != nil {
		t.Error(err)
	}
	ready = false
	if err := station.Ready(context.Background(), stationAPI); err == nil || !strings.Contains(err.Error(), "503") {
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
