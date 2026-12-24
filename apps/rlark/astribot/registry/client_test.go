package registry

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry/registrytest"
)

// The registry is reached where the environment says, by the CA it names, or by an address that asks for none (an
// http:// entry on the site's tunnel).
func TestNewRecordsTakesTheEnvironmentsRegistry(t *testing.T) {
	served := registrytest.New()
	server := httptest.NewTLSServer(served)
	defer server.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "registry-ca.crt")
	_ = os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o644)
	client, err := NewClient(context.Background(), "registry.rlark.internal:5443", Access{Address: server.URL, CA: ca}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := client.has(context.Background(), "/v2/rlark/agent/manifests/sha256:0"); err != nil || held {
		t.Errorf("%v %v", held, err)
	}

	plain := httptest.NewServer(registrytest.New())
	defer plain.Close()
	open, err := NewClient(context.Background(), "registry.rlark.internal:5443", Access{Address: plain.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("1", 40)
	data, _ := os.ReadFile(registrytest.WriteTree(t, commit, map[string]string{"README.md": commit}))
	if _, err := open.PushSource(context.Background(), "fleet/source", "main", data); err != nil {
		t.Fatal(err)
	}
	if held, err := open.has(context.Background(), "/v2/fleet/source/manifests/"+commit); err != nil || !held {
		t.Errorf("by the tunnel's entry: %v %v", held, err)
	}
}

// A commit is pushed as its tree, tagged by the commit and annotated with it and its branch; what is no git archive
// is not pushed.
func TestSourcePush(t *testing.T) {
	served := registrytest.New()
	server := httptest.NewServer(served)
	defer server.Close()
	client, err := NewClient(context.Background(), "", Access{Address: server.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	commit := strings.Repeat("1", 40)
	data, _ := os.ReadFile(registrytest.WriteTree(t, commit, map[string]string{"README.md": commit}))
	if pushed, err := client.PushSource(ctx, "fleet/source", "main", data); err != nil || pushed != commit {
		t.Fatalf("%v %v", pushed, err)
	}
	manifest := served.Manifests["/v2/fleet/source/manifests/"+commit]
	if !strings.Contains(manifest, `"rlark.io/branch":"main"`) || !strings.Contains(manifest, `"rlark.io/commit":"`+commit+`"`) || !strings.Contains(manifest, sourceArtifact) {
		t.Errorf("the tree's manifest %s", manifest)
	}
	if _, err := client.PushSource(ctx, "fleet/source", "main", []byte("not an archive")); err == nil {
		t.Error("pushed what is no git archive")
	}
}

// A blob of megabytes goes up in chunks, each its own request, and arrives whole under its digest.
func TestABlobGoesUpInChunks(t *testing.T) {
	served := registrytest.New()
	server := httptest.NewServer(served)
	defer server.Close()
	client, err := NewClient(context.Background(), "registry.rlark.internal:5443", Access{Address: server.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("0123456789abcdef"), (5*uploadChunk+uploadChunk/2)/16)
	blob, err := client.pushBlob(context.Background(), "fleet/source", data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(served.Data[blob], data) {
		t.Errorf("%s arrived as %d bytes of %d", blob, len(served.Data[blob]), len(data))
	}
	// Chunks the registry took without its answer reaching the client: the upload goes on from what it has.
	served.Lose = 3
	other := bytes.Repeat([]byte("fedcba9876543210"), (3*uploadChunk)/16)
	if blob, err := client.pushBlob(context.Background(), "fleet/source", other); err != nil || !bytes.Equal(served.Data[blob], other) {
		t.Errorf("after lost answers: %v, %d bytes of %d", err, len(served.Data[blob]), len(other))
	}
	// One the registry has is not uploaded again.
	served.Data[blob] = nil
	if again, err := client.pushBlob(context.Background(), "fleet/source", data); err != nil || again != blob || served.Data[blob] != nil {
		t.Errorf("uploaded again: %v", err)
	}
}

// A tree goes up in layers; a commit that changes a file sends the layer it is in, and its layers hold the tree whole.
func TestATreeGoesUpInLayers(t *testing.T) {
	served := registrytest.New()
	server := httptest.NewServer(served)
	defer server.Close()
	client, err := NewClient(context.Background(), "", Access{Address: server.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	random := rand.New(rand.NewPCG(1, 2))
	content := func(size int) string {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(random.IntN(256))
		}
		return string(data)
	}
	files := map[string]string{"go.work": "go 1.26\n", "README.md": "tree\n"}
	for _, directory := range []string{"apps/rlark/astribot/release", "apps/rlark/pkg/gateway", "apps/rlark-ui/src", "astribot/station/controller", "astribot/release"} {
		for i := range 4 {
			files[fmt.Sprintf("%s/file-%d", directory, i)] = content(200 << 10)
		}
	}
	first, second := strings.Repeat("a", 40), strings.Repeat("b", 40)
	push := func(commit string) int {
		before := len(served.Uploaded)
		data, _ := os.ReadFile(registrytest.WriteTree(t, commit, files))
		if _, err := client.PushSource(ctx, "fleet/source", "main", data); err != nil {
			t.Fatal(err)
		}
		return len(served.Uploaded) - before
	}
	if sent := push(first); sent < 5 {
		t.Fatalf("the tree went up in %d blobs", sent)
	}
	files["apps/rlark/astribot/release/file-2"] = content(200 << 10)
	if sent := push(second); sent != 1 {
		t.Errorf("a change of one file sent %d layers", sent)
	}

	var manifest struct {
		Layers []struct{ Digest, MediaType string }
	}
	if err := json.Unmarshal([]byte(served.Manifests["/v2/fleet/source/manifests/"+second]), &manifest); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, layer := range manifest.Layers {
		uncompressed, err := gzip.NewReader(bytes.NewReader(served.Data[layer.Digest]))
		if err != nil || layer.MediaType != sourceLayer {
			t.Fatalf("layer %s (%s): %v", layer.Digest, layer.MediaType, err)
		}
		reader := tar.NewReader(uncompressed)
		for {
			header, err := reader.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(reader)
			got[header.Name] = string(data)
		}
	}
	if !maps.Equal(got, files) {
		t.Errorf("the layers hold %d files of %d", len(got), len(files))
	}
}
