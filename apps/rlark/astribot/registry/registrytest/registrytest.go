// Package registrytest is what tests of a registry's clients run against: a registry, and an archive of a tree to push
// to it.
package registrytest

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Registry is as much of a registry as copies, installers and the trees pushed need.
type Registry struct {
	mu     sync.Mutex
	upload []byte
	// Lose is how many chunks are not answered: the first not taken, later ones taken (an uplink that drops them).
	Lose int
	// Linked are the blobs each repository has, by repository@digest; Uploaded the blobs that came up (not had); Data
	// the content of a blob by its digest; Manifests a manifest by its path.
	Linked    map[string]bool
	Uploaded  []string
	Data      map[string][]byte
	Manifests map[string]string
}

// New is a registry that holds nothing.
func New() *Registry {
	return &Registry{Linked: map[string]bool{}, Data: map[string][]byte{}, Manifests: map[string]string{}}
}

func (r *Registry) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	path := request.URL.Path
	switch {
	case strings.HasPrefix(path, "/v2/upload/"):
		r.serveUpload(w, request)
	case strings.Contains(path, "/manifests/"):
		r.serveManifest(w, request)
	case request.Method == http.MethodPost && strings.HasSuffix(path, "/blobs/uploads/"):
		w.Header().Set("Location", uploadLocation(strings.TrimSuffix(strings.TrimPrefix(path, "/v2/"), "/blobs/uploads/")))
		w.WriteHeader(http.StatusAccepted)
	case strings.Contains(path, "/blobs/"):
		r.serveBlob(w, request)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func uploadLocation(repository string) string { return "/v2/upload/1?repository=" + repository }

// serveUpload takes the chunks of the one upload there is, says how far it has come, and closes it.
func (r *Registry) serveUpload(w http.ResponseWriter, request *http.Request) {
	repository := request.URL.Query().Get("repository")
	switch request.Method {
	case http.MethodPatch:
		body, _ := io.ReadAll(request.Body)
		w.Header().Set("Location", uploadLocation(repository))
		w.WriteHeader(r.takeChunk(body, request.Header.Get("Content-Range")))
	case http.MethodGet:
		w.Header().Set("Location", uploadLocation(repository))
		// As distribution says it: 0-0 of an upload that has nothing yet.
		w.Header().Set("Range", fmt.Sprintf("0-%d", max(len(r.upload)-1, 0)))
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPut:
		chunk, _ := io.ReadAll(request.Body)
		body := append(r.upload, chunk...)
		r.upload = nil
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256(body))
		if request.URL.Query().Get("digest") != digest {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r.Linked[repository+"@"+digest] = true
		r.Uploaded = append(r.Uploaded, digest)
		r.Data[digest] = body
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// takeChunk takes a chunk at the offset the upload has reached and returns the status it is answered with. Of the
// chunks to lose, the first of an upload is never taken; a later one is taken without the answer saying so.
func (r *Registry) takeChunk(body []byte, contentRange string) int {
	if contentRange != fmt.Sprintf("%d-%d", len(r.upload), len(r.upload)+len(body)-1) {
		return http.StatusRequestedRangeNotSatisfiable
	}
	lost, first := r.Lose > 0, len(r.upload) == 0
	if lost {
		r.Lose--
	}
	if !lost || !first {
		r.upload = append(r.upload, body...)
	}
	if lost {
		return http.StatusBadGateway
	}
	return http.StatusAccepted
}

func (r *Registry) serveManifest(w http.ResponseWriter, request *http.Request) {
	path := request.URL.Path
	if request.Method == http.MethodPut {
		body, _ := io.ReadAll(request.Body)
		r.Manifests[path] = string(body)
		w.WriteHeader(http.StatusCreated)
		return
	}
	// As the site's registry answers: an OCI manifest is found only for a client that accepts one.
	manifest, found := r.Manifests[path]
	if !found || !strings.Contains(request.Header.Get("Accept"), "application/vnd.oci.image.manifest.v1+json") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var kind struct{ MediaType string }
	_ = json.Unmarshal([]byte(manifest), &kind)
	w.Header().Set("Content-Type", kind.MediaType)
	if request.Method == http.MethodGet {
		_, _ = io.WriteString(w, manifest)
	}
}

// serveBlob answers a HEAD by the blobs the repository has, a GET by the ones the registry has.
func (r *Registry) serveBlob(w http.ResponseWriter, request *http.Request) {
	repository, digest, _ := strings.Cut(strings.TrimPrefix(request.URL.Path, "/v2/"), "/blobs/")
	data, found := r.Data[digest]
	if request.Method == http.MethodHead {
		found = r.Linked[repository+"@"+digest]
	}
	if !found {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if request.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

// WriteTree writes files as `git archive <commit>` does and returns the archive's path; without a commit it is no
// archive of one.
func WriteTree(t *testing.T, commit string, files map[string]string) string {
	path := filepath.Join(t.TempDir(), "tree.tar")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	writer := tar.NewWriter(f)
	if commit != "" {
		// What git archive writes first: the commit, in a pax global header.
		if err := writer.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": commit}}); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range files {
		if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(writer, content)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
