package registry

import (
	"context"
	"fmt"
	"strings"
)

// blobRetries is how many times a blob is sent again after a send that failed (a tunnel that dropped it).
const blobRetries = 3

// Copy copies the image from@reference of c into to of target, by digest: the manifests and blobs target lacks,
// streamed (an image of gigabytes is never held), an index with every manifest it lists. tag, if any, names it in
// target besides. It returns the image's digest, which target holds once Copy returns.
func (c *Client) Copy(ctx context.Context, target *Client, from, reference, to, tag string) (string, error) {
	if strings.HasPrefix(reference, "sha256:") && tag == "" {
		if held, err := target.HasManifest(ctx, to, reference); err != nil || held {
			return reference, err
		}
	}
	stored, err := c.ReadManifest(ctx, from, reference)
	if err != nil {
		return "", err
	}
	switch stored.MediaType {
	case MediaTypeOCIIndex, MediaTypeDockerList:
		for _, manifest := range stored.Manifest.Manifests {
			if _, err := c.Copy(ctx, target, from, manifest.Digest, to, ""); err != nil {
				return "", err
			}
		}
	case MediaTypeOCIManifest, MediaTypeDockerManifest:
		for _, blob := range append(stored.Manifest.Layers, stored.Manifest.Config) {
			if err := c.copyBlob(ctx, target, from, to, blob); err != nil {
				return "", err
			}
		}
	default:
		return "", fmt.Errorf("%s@%s is a %q, not an image", from, reference, stored.MediaType)
	}
	for _, name := range []string{stored.Digest, tag} {
		if name != "" {
			if err := target.putManifest(ctx, to, name, stored.MediaType, stored.Data); err != nil {
				return "", err
			}
		}
	}
	return stored.Digest, nil
}

// copyBlob sends a blob of c into target unless it holds it, again up to blobRetries times when a send fails.
func (c *Client) copyBlob(ctx context.Context, target *Client, from, to string, blob Descriptor) error {
	if held, err := target.has(ctx, "/v2/"+to+"/blobs/"+blob.Digest); err != nil || held {
		return err
	}
	for attempt := 0; ; attempt++ {
		err := c.sendBlob(ctx, target, from, to, blob.Digest, blob.Size)
		if err == nil || attempt == blobRetries || ctx.Err() != nil {
			return err
		}
	}
}

// sendBlob streams a blob of c into target, whole.
func (c *Client) sendBlob(ctx context.Context, target *Client, from, to, digest string, size int64) error {
	source, err := c.Blob(ctx, from, digest)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	location, err := target.startUpload(ctx, to)
	if err != nil {
		return err
	}
	return target.finish(ctx, location, digest, source, size)
}
