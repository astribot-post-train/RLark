package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
)

// The trees Fleet's build Jobs build are not fetched from GitHub, which the cloud's build node does not reach: Fleet's
// build pushes the tree of the commit to the registry (fleet/source), tagged by the commit and annotated with it and
// the branch, and the Job reads it from there.
//
// A tree goes up in layers, its directories' (sourceLayerSize each at most, a directory larger split by the next
// level), each a reproducible tar (its entries by name, dated 0, owned by 0) gzipped: a layer the repository holds
// is not uploaded again, so a commit that changes a few files sends only the layers they are in over a slow uplink.
const (
	sourceArtifact  = "application/vnd.rlark.source.v1"
	sourceLayer     = "application/vnd.rlark.source.tree.v1.tar+gzip"
	branchNote      = "rlark.io/branch"
	commitNote      = "rlark.io/commit"
	sourceLayerSize = 1 << 20
)

type treeEntry struct {
	header tar.Header
	data   []byte
}

// sourceManifest is a tree's OCI artifact: its layers, its time, and the commit and branch it is of.
type sourceManifest struct {
	SchemaVersion int                   `json:"schemaVersion"`
	MediaType     string                `json:"mediaType"`
	ArtifactType  string                `json:"artifactType"`
	Config        registry.Descriptor   `json:"config"`
	Layers        []registry.Descriptor `json:"layers"`
	Annotations   map[string]string     `json:"annotations"`
}

// PushSource writes the tree of a branch's head (a `git archive` of the commit, which its header names) under
// repository:<commit>, and returns the commit.
func (r *RegistryClient) PushSource(ctx context.Context, repository, branch string, archive []byte) (string, error) {
	commit, entries, err := readArchive(archive)
	if err != nil {
		return "", err
	}
	config, err := r.pushDescribed(ctx, repository, "application/vnd.oci.empty.v1+json", []byte("{}"))
	if err != nil {
		return "", err
	}
	manifest := sourceManifest{
		SchemaVersion: 2, MediaType: registry.MediaTypeOCIManifest, ArtifactType: sourceArtifact, Config: config,
		Annotations: map[string]string{"org.opencontainers.image.created": time.Now().UTC().Format(time.RFC3339), branchNote: branch, commitNote: commit},
	}
	var groups [][]treeEntry
	splitTree(entries, 0, &groups)
	for _, group := range groups {
		data, err := treeLayer(group)
		if err != nil {
			return "", err
		}
		layer, err := r.pushDescribed(ctx, repository, sourceLayer, data)
		if err != nil {
			return "", err
		}
		manifest.Layers = append(manifest.Layers, layer)
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	return commit, r.putManifest(ctx, repository, commit, registry.MediaTypeOCIManifest, data)
}

// pushDescribed uploads a blob and returns its entry in a manifest.
func (r *RegistryClient) pushDescribed(ctx context.Context, repository, mediaType string, data []byte) (registry.Descriptor, error) {
	digest, err := r.pushBlob(ctx, repository, data)
	return registry.Descriptor{MediaType: mediaType, Digest: digest, Size: int64(len(data))}, err
}

// readArchive is the commit a `git archive` is of and its entries by name: whatever order the archive has them in,
// the same files are the same layers.
func readArchive(archive []byte) (commit string, entries []treeEntry, err error) {
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, err
		}
		if header.Typeflag == tar.TypeXGlobalHeader {
			commit = header.PAXRecords["comment"]
			continue
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return "", nil, err
		}
		entries = append(entries, treeEntry{header: *header, data: data})
	}
	if commit == "" {
		return "", nil, errors.New("the archive names no commit in its header: it is not what `git archive <commit>` writes")
	}
	slices.SortFunc(entries, func(a, b treeEntry) int { return strings.Compare(a.header.Name, b.header.Name) })
	return commit, entries, nil
}

// splitTree groups the entries below depth: all of them when they are small enough, each directory's otherwise, and
// the entries of this level in runs of sourceLayerSize.
func splitTree(entries []treeEntry, depth int, groups *[][]treeEntry) {
	size := 0
	for _, entry := range entries {
		size += len(entry.data)
	}
	if size <= sourceLayerSize {
		if len(entries) > 0 {
			*groups = append(*groups, entries)
		}
		return
	}
	var here []treeEntry
	below := map[string][]treeEntry{}
	for _, entry := range entries {
		parts := strings.Split(strings.TrimSuffix(entry.header.Name, "/"), "/")
		if len(parts) > depth+1 {
			below[parts[depth]] = append(below[parts[depth]], entry)
		} else {
			here = append(here, entry)
		}
	}
	run, runSize := []treeEntry(nil), 0
	for _, entry := range here {
		if runSize > 0 && runSize+len(entry.data) > sourceLayerSize {
			*groups, run, runSize = append(*groups, run), nil, 0
		}
		run, runSize = append(run, entry), runSize+len(entry.data)
	}
	if len(run) > 0 {
		*groups = append(*groups, run)
	}
	for _, name := range slices.Sorted(maps.Keys(below)) {
		splitTree(below[name], depth+1, groups)
	}
}

// treeLayer is the entries as a tar dated 0 and owned by 0, gzipped: the same entries are the same bytes.
func treeLayer(entries []treeEntry) ([]byte, error) {
	var buffer bytes.Buffer
	compressed, err := gzip.NewWriterLevel(&buffer, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	archive := tar.NewWriter(compressed)
	for _, entry := range entries {
		header := tar.Header{Typeflag: entry.header.Typeflag, Name: entry.header.Name, Linkname: entry.header.Linkname, Size: entry.header.Size,
			Mode: entry.header.Mode, ModTime: time.Unix(0, 0)}
		if err := archive.WriteHeader(&header); err != nil {
			return nil, err
		}
		if _, err := archive.Write(entry.data); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	if err := compressed.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
