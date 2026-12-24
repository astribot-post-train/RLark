package release

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
)

// ociImageName is the annotation of an OCI layout's index entry that containerd imports the image by (ctr images
// import): its whole name, here the registry's name, repository and digest a Pod names it by.
const ociImageName = "io.containerd.image.name"

// Archive writes the images (names by digest, of the registry r is) to w as an OCI image layout in a tar, of one
// platform (os/architecture): an index with its manifest of the platform alone, a single image only when it is of
// the platform. Each is named by its whole name, so a node that imports the archive has it as a Pod names it and
// pulls nothing. It returns the images of the platform, which the archive holds; the others are not in it.
func (r *RegistryClient) Archive(ctx context.Context, w io.Writer, images []string, platform string) ([]string, error) {
	archive := ociArchive{registry: r, out: tar.NewWriter(w), written: map[string]bool{}}
	layout := `{"imageLayoutVersion":"1.0.0"}`
	if err := archive.write("oci-layout", int64(len(layout)), strings.NewReader(layout)); err != nil {
		return nil, err
	}
	index := struct {
		SchemaVersion int                   `json:"schemaVersion"`
		MediaType     string                `json:"mediaType"`
		Manifests     []registry.Descriptor `json:"manifests"`
	}{SchemaVersion: 2, MediaType: registry.MediaTypeOCIIndex, Manifests: []registry.Descriptor{}}
	var held []string
	for _, image := range images {
		entry, ofPlatform, err := archive.image(ctx, image, platform)
		if err != nil {
			return nil, err
		}
		if ofPlatform {
			index.Manifests = append(index.Manifests, entry)
			held = append(held, image)
		}
	}
	data, _ := json.Marshal(index)
	if err := archive.write("index.json", int64(len(data)), bytes.NewReader(data)); err != nil {
		return nil, err
	}
	return held, archive.out.Close()
}

// image writes the blobs and manifests an image has of platform and returns its entry in the layout's index; nothing
// where it has none of the platform.
func (a *ociArchive) image(ctx context.Context, image, platform string) (entry registry.Descriptor, ofPlatform bool, err error) {
	name, digest, _ := strings.Cut(image, "@")
	_, repository, _ := strings.Cut(name, "/")
	top, topType, err := a.registry.manifest(ctx, repository, digest)
	if err != nil {
		return entry, false, err
	}
	data, of, parts, err := a.registry.platformManifest(ctx, repository, top, topType, platform)
	if err != nil {
		return entry, false, fmt.Errorf("%s: %w", image, err)
	}
	if data == nil {
		return entry, false, nil
	}
	for _, part := range append(parts.Layers, parts.Config) {
		if err := a.blob(ctx, repository, part.Digest, part.Size, nil); err != nil {
			return entry, false, err
		}
	}
	if of != "" {
		if err := a.blob(ctx, repository, of, int64(len(data)), data); err != nil {
			return entry, false, err
		}
	}
	if err := a.blob(ctx, repository, digest, int64(len(top)), top); err != nil {
		return entry, false, err
	}
	return registry.Descriptor{MediaType: topType, Digest: digest, Size: int64(len(top)), Annotations: map[string]string{ociImageName: image}}, true, nil
}

// platformManifest is the manifest of platform of an image whose top manifest is top: of an index, its manifest of
// the platform (of, its digest); a single image itself, when its config says it is of the platform. data is nil when
// the image has none of the platform.
func (r *RegistryClient) platformManifest(ctx context.Context, repository string, top []byte, topType, platform string) ([]byte, string, registry.Manifest, error) {
	var parts registry.Manifest
	if err := json.Unmarshal(top, &parts); err != nil {
		return nil, "", registry.Manifest{}, err
	}
	if topType == registry.MediaTypeOCIIndex || topType == registry.MediaTypeDockerList {
		at := slices.IndexFunc(parts.Manifests, func(m registry.Descriptor) bool {
			return m.Platform != nil && m.Platform.OS+"/"+m.Platform.Architecture == platform
		})
		if at < 0 {
			return nil, "", registry.Manifest{}, nil
		}
		of := parts.Manifests[at].Digest
		data, _, err := r.manifest(ctx, repository, of)
		if err != nil {
			return nil, "", registry.Manifest{}, err
		}
		var child registry.Manifest
		if err := json.Unmarshal(data, &child); err != nil {
			return nil, "", registry.Manifest{}, err
		}
		return data, of, child, nil
	}
	config, err := r.blob(ctx, repository, parts.Config.Digest)
	if err != nil {
		return nil, "", registry.Manifest{}, err
	}
	defer func() { _ = config.Close() }()
	var is struct{ OS, Architecture string }
	if err := json.NewDecoder(config).Decode(&is); err != nil {
		return nil, "", registry.Manifest{}, fmt.Errorf("its config: %w", err)
	}
	if is.OS+"/"+is.Architecture != platform {
		return nil, "", registry.Manifest{}, nil
	}
	return top, "", parts, nil
}

// ociArchive is an OCI image layout being written as a tar, each blob once under its digest.
type ociArchive struct {
	registry *RegistryClient
	out      *tar.Writer
	written  map[string]bool
}

func (a *ociArchive) write(name string, size int64, from io.Reader) error {
	if err := a.out.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: size, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err := io.Copy(a.out, from)
	return err
}

// blob writes data, or the registry's blob of repository streamed and verified, once.
func (a *ociArchive) blob(ctx context.Context, repository, digest string, size int64, data []byte) error {
	if a.written[digest] {
		return nil
	}
	a.written[digest] = true
	name := "blobs/sha256/" + strings.TrimPrefix(digest, "sha256:")
	if data != nil {
		return a.write(name, size, bytes.NewReader(data))
	}
	body, err := a.registry.blob(ctx, repository, digest)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	sum := sha256.New()
	if err := a.write(name, size, io.TeeReader(body, sum)); err != nil {
		return err
	}
	if got := fmt.Sprintf("sha256:%x", sum.Sum(nil)); got != digest {
		return fmt.Errorf("registry %s: %s@%s: the blob is %s", a.registry.Registry, repository, digest, got)
	}
	return nil
}
