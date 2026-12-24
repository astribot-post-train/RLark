// Package registry reads and writes OCI registry content: it parses and validates what a registry holds, copies images
// between two, and pushes trees.
package registry

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	registryManifestLimit = 4 << 20
	registryConfigLimit   = 4 << 20
)

// The kinds of manifest an image is: an index of per-platform manifests, or one image.
const (
	MediaTypeOCIIndex       = "application/vnd.oci.image.index.v1+json"
	MediaTypeOCIManifest    = "application/vnd.oci.image.manifest.v1+json"
	MediaTypeDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	MediaTypeDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
)

const (
	attestationReferenceType = "vnd.docker.reference.type"
	attestationManifestType  = "attestation-manifest"
)

// ImageInfo is the immutable metadata derived from one manifest digest.
type ImageInfo struct {
	Created   *time.Time
	Size      int64
	Platforms []string
}

// TagDetail reports metadata for one published tag.
type TagDetail struct {
	Tag       string   `json:"tag"`
	Digest    string   `json:"digest,omitempty"`
	Created   string   `json:"created,omitempty"`
	Size      int64    `json:"size,omitempty"`
	Platforms []string `json:"platforms,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// Descriptor is one entry of a manifest: a blob (config, layer) or, in an index, a per-platform manifest.
type Descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Platform    *Platform         `json:"platform,omitempty"`
}

type Platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant,omitempty"`
}

// Manifest is an image manifest or an index of them, as far as RLark reads or writes either.
type Manifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	ArtifactType  string            `json:"artifactType,omitzero"`
	Config        Descriptor        `json:"config,omitzero"`
	Layers        []Descriptor      `json:"layers,omitzero"`
	Manifests     []Descriptor      `json:"manifests,omitzero"`
	Annotations   map[string]string `json:"annotations,omitzero"`
}

// ManifestContent is a manifest's bytes as a registry holds them, their digest and the media type it answers them with.
type ManifestContent struct {
	Digest, MediaType string
	Data              []byte
}

var digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// ValidDigest reports whether a string can be used as a sha256 registry digest.
func ValidDigest(value string) bool { return digestPattern.MatchString(value) }

// Read binds requests to the registry and credentials already approved by the caller. An answer of any status but 200 is
// an error.
type Read func(context.Context, string) (*http.Response, error)

var errRegistryImageUnavailable = errors.New("image metadata unavailable")

// ResolveImageInfo reads a manifest and verifies the config and any selected child digest.
func ResolveImageInfo(ctx context.Context, read Read, repository string, content ManifestContent) (ImageInfo, error) {
	var document Manifest
	if err := json.Unmarshal(content.Data, &document); err != nil {
		return ImageInfo{}, errRegistryImageUnavailable
	}
	switch cmp.Or(document.MediaType, content.MediaType) {
	case MediaTypeOCIIndex, MediaTypeDockerList:
		platforms, chosen := indexPlatforms(document.Manifests)
		if chosen == nil {
			return ImageInfo{}, errRegistryImageUnavailable
		}
		fetched, err := FetchManifest(ctx, read, repository, chosen.Digest, chosen.Digest)
		if err != nil {
			return ImageInfo{}, err
		}
		var child Manifest
		if err := json.Unmarshal(fetched.Data, &child); err != nil {
			return ImageInfo{}, errRegistryImageUnavailable
		}
		// An OCI manifest may leave its own media type out; an index in an index is no image.
		if !slices.Contains([]string{"", MediaTypeOCIManifest, MediaTypeDockerManifest}, child.MediaType) {
			return ImageInfo{}, errRegistryImageUnavailable
		}
		info, err := imageInfoFromManifest(ctx, read, repository, child)
		if err != nil {
			return ImageInfo{}, err
		}
		info.Platforms = platforms
		return info, nil
	case MediaTypeOCIManifest, MediaTypeDockerManifest:
		return imageInfoFromManifest(ctx, read, repository, document)
	default:
		return ImageInfo{}, errRegistryImageUnavailable
	}
}

// indexPlatforms lists real platforms in an index, skipping attestation
// entries, and picks linux/amd64 or else the first real platform.
func indexPlatforms(manifests []Descriptor) ([]string, *Descriptor) {
	var platforms []string
	var chosen *Descriptor
	for i := range manifests {
		entry := &manifests[i]
		attestation := entry.Annotations[attestationReferenceType] == attestationManifestType
		runs := entry.Platform != nil && entry.Platform.OS != "unknown" && !attestation
		if !runs || !ValidDigest(entry.Digest) {
			continue
		}
		platforms = append(platforms, entry.Platform.name())
		if chosen == nil || entry.Platform.linuxAMD64() && !chosen.Platform.linuxAMD64() {
			chosen = entry
		}
	}
	return platforms, chosen
}

func (p Platform) linuxAMD64() bool { return p.OS == "linux" && p.Architecture == "amd64" }

func (p Platform) name() string {
	name := p.OS + "/" + p.Architecture
	if p.Variant != "" {
		name += "/" + p.Variant
	}
	return name
}

func imageInfoFromManifest(ctx context.Context, read Read, repository string, manifest Manifest) (ImageInfo, error) {
	if !ValidDigest(manifest.Config.Digest) || manifest.Config.Size < 0 || manifest.Config.Size > registryConfigLimit {
		return ImageInfo{}, errRegistryImageUnavailable
	}
	size := manifest.Config.Size
	for _, layer := range manifest.Layers {
		if layer.Size < 0 || layer.Size > math.MaxInt64-size {
			return ImageInfo{}, errRegistryImageUnavailable
		}
		size += layer.Size
	}
	response, err := read(ctx, "/v2/"+repository+"/blobs/"+manifest.Config.Digest)
	if err != nil {
		return ImageInfo{}, fmt.Errorf("fetch image config: %w", err)
	}
	defer response.Body.Close()
	body, err := readLimited(response.Body, registryConfigLimit)
	if err != nil || Digest(body) != manifest.Config.Digest {
		return ImageInfo{}, errRegistryImageUnavailable
	}
	var config struct {
		Created *time.Time `json:"created"`
		Platform
	}
	if err := json.Unmarshal(body, &config); err != nil {
		return ImageInfo{}, errRegistryImageUnavailable
	}
	info := ImageInfo{Created: config.Created, Size: size}
	if config.OS != "" && config.Architecture != "" {
		info.Platforms = []string{config.Platform.name()}
	}
	return info, nil
}

// FetchManifest GETs a manifest by tag or digest and verifies that its
// content matches the digest reported by the registry (or the requested one).
func FetchManifest(ctx context.Context, read Read, repository, reference, expected string) (ManifestContent, error) {
	response, err := read(ctx, "/v2/"+repository+"/manifests/"+reference)
	if err != nil {
		return ManifestContent{}, fmt.Errorf("fetch manifest: %w", err)
	}
	defer response.Body.Close()
	body, err := readLimited(response.Body, registryManifestLimit)
	if err != nil {
		return ManifestContent{}, err
	}
	digest := Digest(body)
	if reported := response.Header.Get("Docker-Content-Digest"); reported != "" && reported != digest {
		return ManifestContent{}, errRegistryImageUnavailable
	}
	if expected != "" && expected != digest {
		return ManifestContent{}, fmt.Errorf("%w: %s@%s: the registry answered a manifest of %s", errRegistryImageUnavailable, repository, reference, digest)
	}
	mediaType, _, _ := strings.Cut(response.Header.Get("Content-Type"), ";")
	return ManifestContent{Digest: digest, MediaType: strings.TrimSpace(mediaType), Data: body}, nil
}

func readLimited(reader io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read registry response: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, errRegistryImageUnavailable
	}
	return body, nil
}

// Digest is the sha256 digest content is named by in a registry.
func Digest(body []byte) string {
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
}
