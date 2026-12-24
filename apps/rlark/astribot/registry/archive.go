package registry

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
)

// ociImageName is the annotation of an OCI layout's index entry that containerd imports the image by (ctr images
// import): its whole name, here the registry's name, repository and digest a Pod names it by.
const ociImageName = "io.containerd.image.name"

// Archive writes the images (names by digest, of the registry c is) to w as an OCI image layout in a tar, of one
// platform (os/architecture): an index with its manifest of the platform alone, a single image only when it is of
// the platform. Each is named by its whole name, so a node that imports the archive has it as a Pod names it and
// pulls nothing. It returns the images of the platform, which the archive holds; the others are not in it.
func (c *Client) Archive(ctx context.Context, w io.Writer, images []string, platform string) ([]string, error) {
	archive := ociArchive{registry: c, out: tar.NewWriter(w), written: map[string]bool{}}
	layout := `{"imageLayoutVersion":"1.0.0"}`
	if err := archive.write("oci-layout", int64(len(layout)), strings.NewReader(layout)); err != nil {
		return nil, err
	}
	index := Manifest{SchemaVersion: 2, MediaType: MediaTypeOCIIndex, Manifests: []Descriptor{}}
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
func (a *ociArchive) image(ctx context.Context, image, platform string) (entry Descriptor, ofPlatform bool, err error) {
	name, digest, _ := strings.Cut(image, "@")
	_, repository, _ := strings.Cut(name, "/")
	top, err := a.registry.ReadManifest(ctx, repository, digest)
	if err != nil {
		return entry, false, err
	}
	run, ofPlatform, err := a.registry.platformManifest(ctx, repository, top, platform)
	if err != nil {
		return entry, false, fmt.Errorf("%s: %w", image, err)
	}
	if !ofPlatform {
		return entry, false, nil
	}
	for _, part := range append(run.Manifest.Layers, run.Manifest.Config) {
		if err := a.blob(ctx, repository, part.Digest, part.Size, nil); err != nil {
			return entry, false, err
		}
	}
	// A single image is its own manifest of the platform, written once.
	for _, manifest := range []StoredManifest{run, top} {
		if err := a.blob(ctx, repository, manifest.Digest, int64(len(manifest.Data)), manifest.Data); err != nil {
			return entry, false, err
		}
	}
	return Descriptor{MediaType: top.MediaType, Digest: digest, Size: int64(len(top.Data)), Annotations: map[string]string{ociImageName: image}}, true, nil
}

// platformManifest is what a node of the platform runs of an image whose manifest is top: an index's manifest of the
// platform, or the image itself. found is false when the image has none of the platform.
func (c *Client) platformManifest(ctx context.Context, repository string, top StoredManifest, platform string) (manifest StoredManifest, found bool, err error) {
	if top.MediaType != MediaTypeOCIIndex && top.MediaType != MediaTypeDockerList {
		found, err = c.configIsOf(ctx, repository, top.Manifest.Config.Digest, platform)
		return top, found, err
	}
	at := slices.IndexFunc(top.Manifest.Manifests, func(m Descriptor) bool {
		return m.Platform != nil && m.Platform.OS+"/"+m.Platform.Architecture == platform
	})
	if at < 0 {
		return StoredManifest{}, false, nil
	}
	manifest, err = c.ReadManifest(ctx, repository, top.Manifest.Manifests[at].Digest)
	return manifest, true, err
}

// configIsOf says whether the config of a single image names the platform.
func (c *Client) configIsOf(ctx context.Context, repository, config, platform string) (bool, error) {
	body, err := c.Blob(ctx, repository, config)
	if err != nil {
		return false, err
	}
	defer func() { _ = body.Close() }()
	var is struct{ OS, Architecture string }
	if err := json.NewDecoder(body).Decode(&is); err != nil {
		return false, fmt.Errorf("its config: %w", err)
	}
	return is.OS+"/"+is.Architecture == platform, nil
}

// ociArchive is an OCI image layout being written as a tar, each blob once under its digest.
type ociArchive struct {
	registry *Client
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
	body, err := a.registry.Blob(ctx, repository, digest)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	sum := sha256.New()
	if err := a.write(name, size, io.TeeReader(body, sum)); err != nil {
		return err
	}
	if got := fmt.Sprintf("sha256:%x", sum.Sum(nil)); got != digest {
		return fmt.Errorf("registry %s: %s@%s: the blob is %s", a.registry.Name, repository, digest, got)
	}
	return nil
}
