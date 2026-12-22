package containernode

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// testRegistry serves blobs and manifests by digest (and the index also by
// tag "v1") behind basic auth, over TLS with its own CA.
type testRegistry struct {
	server    *httptest.Server
	blobs     map[digest.Digest][]byte
	types     map[digest.Digest]string
	index     digest.Digest
	blobReads atomic.Int32
}

func layer(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		header := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if strings.HasSuffix(name, "/") {
			header = &tar.Header{Name: name, Mode: 0o755, Typeflag: tar.TypeDir}
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func newTestRegistry(t *testing.T) *testRegistry {
	r := &testRegistry{blobs: map[digest.Digest][]byte{}, types: map[digest.Digest]string{}}
	add := func(mediaType string, data []byte) ocispec.Descriptor {
		d := digest.FromBytes(data)
		r.blobs[d], r.types[d] = data, mediaType
		return ocispec.Descriptor{MediaType: mediaType, Digest: d, Size: int64(len(data))}
	}
	marshal := func(v any) []byte { data, _ := json.Marshal(v); return data }
	layers := []ocispec.Descriptor{
		add(ocispec.MediaTypeImageLayerGzip, layer(t, map[string]string{"etc/": "", "etc/gone": "x", "opaque/": "", "opaque/old": "x", "bin/app": "v1"})),
		add(ocispec.MediaTypeImageLayerGzip, layer(t, map[string]string{"etc/.wh.gone": "", "opaque/.wh..wh..opq": "", "opaque/new": "y", "bin/app": "v2"})),
	}
	config := add(ocispec.MediaTypeImageConfig, marshal(ocispec.Image{
		Platform: ocispec.Platform{OS: "linux", Architecture: "amd64"},
		Config:   ocispec.ImageConfig{Entrypoint: []string{"/bin/app"}, Env: []string{"PATH=/bin"}, WorkingDir: "/work"},
	}))
	amd64 := add(ocispec.MediaTypeImageManifest, marshal(ocispec.Manifest{Versioned: specsVersion, MediaType: ocispec.MediaTypeImageManifest, Config: config, Layers: layers}))
	amd64.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64"}
	arm64 := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: digest.FromString("other"), Size: 5,
		Platform: &ocispec.Platform{OS: "linux", Architecture: "arm64"}}
	r.index = add(ocispec.MediaTypeImageIndex, marshal(ocispec.Index{Versioned: specsVersion, MediaType: ocispec.MediaTypeImageIndex,
		Manifests: []ocispec.Descriptor{arm64, amd64}})).Digest

	r.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if user, password, ok := req.BasicAuth(); !ok || user != "rlark" || password != "secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ref := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		if ref == "v1" {
			ref = r.index.String()
		}
		data, ok := r.blobs[digest.Digest(ref)]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.Contains(req.URL.Path, "/blobs/") && req.Method == http.MethodGet {
			r.blobReads.Add(1)
		}
		w.Header().Set("Content-Type", r.types[digest.Digest(ref)])
		w.Header().Set("Docker-Content-Digest", ref)
		w.Write(data)
	}))
	t.Cleanup(r.server.Close)
	return r
}

var specsVersion = specs.Versioned{SchemaVersion: 2}

func testImages(t *testing.T, r *testRegistry) (*images, *corev1.Pod, string) {
	host := strings.TrimPrefix(r.server.URL, "https://")
	ca := filepath.Join(t.TempDir(), "ca.crt")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.server.Certificate().Raw}), 0o644)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "registry", Namespace: "jobs"},
		Type:       corev1.SecretTypeDockerConfigJson,
		Data:       map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{"https://` + host + `":{"auth":"cmxhcms6c2VjcmV0"}}}`)},
	}
	cfg := Config{WorkDirectory: t.TempDir(), RegistryCAs: map[string]string{host: ca}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "jobs"},
		Spec: corev1.PodSpec{ImagePullSecrets: []corev1.LocalObjectReference{{Name: "registry"}}}}
	return newImages(cfg, &cluster{client: fake.NewSimpleClientset(secret)}), pod, host
}

func TestPullFlattensLayersOfTheAMD64Image(t *testing.T) {
	r := newTestRegistry(t)
	i, pod, host := testImages(t, r)
	img, err := i.pull(context.Background(), pod, host+"/fleet/run@"+r.index.String(), corev1.PullIfNotPresent)
	if err != nil {
		t.Fatal(err)
	}
	if img.Digest != r.index.String() || img.Root != filepath.Join(i.cfg.WorkDirectory, "images", r.index.Encoded(), "rootfs") {
		t.Fatalf("image %+v", img)
	}
	if img.Config.Entrypoint[0] != "/bin/app" || img.Config.WorkingDir != "/work" || img.Config.Env[0] != "PATH=/bin" {
		t.Fatalf("config %+v", img.Config)
	}
	for path, want := range map[string]string{"bin/app": "v2", "opaque/new": "y"} {
		if data, err := os.ReadFile(filepath.Join(img.Root, path)); err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v", path, data, err)
		}
	}
	for _, gone := range []string{"etc/gone", "etc/.wh.gone", "opaque/old", "opaque/.wh..wh..opq"} {
		if _, err := os.Lstat(filepath.Join(img.Root, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s survived the whiteouts", gone)
		}
	}

	// A digest reference already unpacked needs no registry.
	r.server.Close()
	if again, err := i.pull(context.Background(), pod, host+"/fleet/run@"+r.index.String(), corev1.PullIfNotPresent); err != nil || again.Root != img.Root {
		t.Fatalf("cached pull: %+v, %v", again, err)
	}
	if _, err := i.pull(context.Background(), pod, host+"/fleet/run@"+r.index.String(), corev1.PullAlways); err == nil {
		t.Fatal("PullAlways must ask the registry")
	}
}

func TestPullByTagDownloadsOnceForConcurrentContainers(t *testing.T) {
	r := newTestRegistry(t)
	i, pod, host := testImages(t, r)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := i.pull(context.Background(), pod, host+"/fleet/run:v1", corev1.PullAlways); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := r.blobReads.Load(); n != 3 { // config and two layers
		t.Fatalf("blob reads = %d, want 3", n)
	}
	if _, err := os.Stat(filepath.Join(i.cfg.WorkDirectory, "images", r.index.Encoded()+".partial")); !os.IsNotExist(err) {
		t.Fatal("partial directory left behind")
	}
}

// A layer whose connection goes silent fails its pull, and the next one works.
func TestPullOfASilentLayerEnds(t *testing.T) {
	defer func(idle time.Duration) { pullIdle = idle }(pullIdle)
	pullIdle = 300 * time.Millisecond
	r := newTestRegistry(t)
	serve := r.server.Config.Handler
	var silenced atomic.Bool
	r.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		blob := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
		if r.types[digest.Digest(blob)] == ocispec.MediaTypeImageLayerGzip && req.Header.Get("Authorization") != "" && silenced.CompareAndSwap(false, true) {
			w.Write(r.blobs[digest.Digest(blob)][:10])
			w.(http.Flusher).Flush()
			<-req.Context().Done()
			return
		}
		serve.ServeHTTP(w, req)
	})
	i, pod, host := testImages(t, r)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ref := host + "/fleet/run@" + r.index.String()
	if _, err := i.pull(ctx, pod, ref, corev1.PullIfNotPresent); err == nil || !strings.Contains(err.Error(), "sent nothing") {
		t.Fatalf("pull of a silent layer: %v", err)
	}
	if _, err := i.pull(ctx, pod, ref, corev1.PullIfNotPresent); err != nil {
		t.Fatal(err)
	}
}

func TestPullWithoutCredentialsFails(t *testing.T) {
	r := newTestRegistry(t)
	i, pod, host := testImages(t, r)
	pod.Spec.ImagePullSecrets = nil
	if _, err := i.pull(context.Background(), pod, host+"/fleet/run:v1", corev1.PullIfNotPresent); err == nil {
		t.Fatal("pull without credentials succeeded")
	}
	if _, err := i.pull(context.Background(), pod, host+"/fleet/run:v1", corev1.PullNever); err == nil {
		t.Fatal("PullNever of an absent image succeeded")
	}
}

func TestCopyRootGivesAFreshWritableRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "rootfs")
	os.MkdirAll(filepath.Join(root, "bin"), 0o755)
	os.WriteFile(filepath.Join(root, "bin", "app"), []byte("v1"), 0o755)
	i := &images{}
	dir := filepath.Join(t.TempDir(), "pods", "uid", "main", "rootfs")
	if err := i.copyRoot(image{Root: root}, dir); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "scratch"), []byte("old run"), 0o644)
	if err := i.copyRoot(image{Root: root}, dir); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "bin", "app")); err != nil || string(data) != "v1" {
		t.Fatalf("bin/app = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "scratch")); !os.IsNotExist(err) {
		t.Fatal("the previous run's writes survived")
	}
}

func TestPruneMakesRoomFromTheLongestUnused(t *testing.T) {
	i := newImages(Config{WorkDirectory: t.TempDir()}, &cluster{})
	name := func(image string) digest.Digest { return digest.FromString(image) }
	dir := func(image string) string { return filepath.Join(i.cfg.WorkDirectory, "images", name(image).Encoded()) }
	for age, image := range []string{"new", "older", "running", "oldest"} {
		if err := os.MkdirAll(filepath.Join(dir(image), "rootfs"), 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir(image), "config.json"), []byte("{}"), 0o644)
		at := time.Now().Add(-time.Duration(age+1) * time.Hour)
		os.Chtimes(dir(image), at, at)
	}
	if _, err := i.cached(name("oldest")); err != nil { // used again just now
		t.Fatal(err)
	}
	images := func() (left []string) {
		for _, image := range []string{"new", "older", "running", "oldest"} {
			if _, err := os.Stat(dir(image)); err == nil {
				left = append(left, image)
			}
		}
		return left
	}
	inUse := map[string]bool{name("running").String(): true}
	full := func(percent ...int) func() (int, error) {
		return func() (int, error) { used := percent[0]; percent = append(percent[1:], used); return used, nil }
	}
	i.mu.RLock() // a container is being made
	for _, diskUsed := range []func() (int, error){full(84), full(99)} {
		if err := i.prune(inUse, diskUsed); err != nil || len(images()) != 4 {
			t.Fatalf("%v, %v", images(), err)
		}
	}
	i.mu.RUnlock()
	if err := i.prune(inUse, full(85, 85, 80)); err != nil || !slices.Equal(images(), []string{"new", "running", "oldest"}) {
		t.Fatalf("one image is enough: %v, %v", images(), err)
	}
	if err := i.prune(inUse, full(99)); err != nil || !slices.Equal(images(), []string{"running"}) {
		t.Fatalf("all but what runs: %v, %v", images(), err)
	}
}
