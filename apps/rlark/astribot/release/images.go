package release

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// siteImage is an image of the release by its repository in the registry and its digest.
type siteImage struct{ repository, digest string }

// imageChanges are the run's images the site's registry lacks.
func (r *Run) imageChanges(ctx context.Context, _ State) ([]Change, error) {
	missing, err := r.missingImages(ctx)
	if err != nil {
		return nil, err
	}
	var changes []Change
	for _, image := range missing {
		changes = append(changes, Change{Stage: "images", What: "site registry " + image.repository, To: image.digest})
	}
	return changes, nil
}

// missingImages are the run's Images, of the registry, that the site's registry does not hold. An image of another
// registry (one only the control plane's machine has, localhost:5555/…) is no business of it.
func (r *Run) missingImages(ctx context.Context) ([]siteImage, error) {
	var missing []siteImage
	for _, image := range r.Images {
		name, digest, byDigest := strings.Cut(image, "@")
		repository, ours := strings.CutPrefix(name, r.Site.Registry.Registry+"/")
		if !byDigest || !ours || slices.Contains(missing, siteImage{repository, digest}) {
			continue
		}
		held, err := r.Site.SiteRegistry.has(ctx, "/v2/"+repository+"/manifests/"+digest)
		if err != nil {
			return nil, err
		}
		if !held {
			missing = append(missing, siteImage{repository, digest})
		}
	}
	return missing, nil
}

func (r *Run) copyImages(ctx context.Context, _ State) error {
	missing, err := r.missingImages(ctx)
	if err != nil {
		return err
	}
	for _, image := range missing {
		if _, err := r.Site.Registry.Copy(ctx, r.Site.SiteRegistry, image.repository, image.digest, image.repository, ""); err != nil {
			return fmt.Errorf("%s@%s: %w", image.repository, image.digest, err)
		}
		r.log.printf("images: %s@%s copied into the site's registry", image.repository, short(image.digest))
	}
	return nil
}
