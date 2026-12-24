package gateway

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
)

const (
	registryDetailsConcurrency = 4
	registryImageCacheEntries  = 4096
)

func (g *Gateway) handleRegistryTagDetails(c *gin.Context) {
	credential, ok := g.registryCredential(c)
	if !ok {
		return
	}
	tags, next, ok := g.listRegistryTags(c, credential)
	if !ok {
		return
	}
	details := make([]registry.TagDetail, len(tags))
	var group errgroup.Group
	group.SetLimit(registryDetailsConcurrency)
	for i, tag := range tags {
		group.Go(func() error {
			details[i] = g.describeRegistryTag(c.Request.Context(), credential, c.Query("repository"), tag)
			return nil
		})
	}
	_ = group.Wait()
	if c.Request.Context().Err() != nil {
		respondUnavailable(c, "registry request canceled")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": details, "next": next})
}

func (g *Gateway) describeRegistryTag(
	ctx context.Context, credential storedImageRegistryCredential, repository, tag string,
) registry.TagDetail {
	detail := registry.TagDetail{Tag: tag}
	read := func(ctx context.Context, path string) (*http.Response, error) {
		response, err := g.requestRegistry(ctx, credential, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			return nil, fmt.Errorf("the registry answered %s", response.Status)
		}
		return response, nil
	}
	manifest, err := registry.FetchManifest(ctx, read, repository, tag, "")
	if err != nil {
		detail.Error = "unavailable"
		return detail
	}
	detail.Digest = manifest.Digest
	key := credential.Registry + "/" + repository + "@" + manifest.Digest
	cached, found := g.registryImages.Get(key)
	info, _ := cached.(registry.ImageInfo)
	if !found {
		info, err = registry.ResolveImageInfo(ctx, read, repository, manifest)
		if err != nil {
			detail.Error = "unavailable"
			return detail
		}
		g.registryImages.Add(key, info)
	}
	if info.Created != nil {
		detail.Created = info.Created.UTC().Format(time.RFC3339)
	}
	detail.Size, detail.Platforms = info.Size, info.Platforms
	return detail
}
