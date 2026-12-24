package gateway

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
)

// registryAccount is the stored account of the registry the request names. On failure it has answered.
func (g *Gateway) registryAccount(c *gin.Context) (account registry.Account, ok bool) {
	id := c.Param("id")
	if validateImageRegistryID(id) != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid registry ID")
		return account, false
	}
	secret, err := getImageRegistrySecret(c.Request.Context(), g.rawClient, g.managementNamespace(), id)
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "image registry not found")
		return account, false
	}
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "cannot read image registry")
		return account, false
	}
	stored, err := registryCredentialIn(secret)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid image registry data")
		return account, false
	}
	return registry.Account{Registry: stored.Registry, Username: stored.Username, Password: stored.Password}, true
}

func (g *Gateway) handleRegistryRepositories(c *gin.Context) {
	if account, ok := g.registryAccount(c); ok {
		page, refused := g.registries.Repositories(c.Request.Context(), account, c.Query("last"))
		respondResult(c, page, refused)
	}
}

// registryTags answers a page of the repository's tags as list tells them.
func registryTags[T any](
	g *Gateway, list func(ctx context.Context, account registry.Account, repository, last string) (registry.Page[T], *refuse.Refusal),
) gin.HandlerFunc {
	return func(c *gin.Context) {
		if account, ok := g.registryAccount(c); ok {
			page, refused := list(c.Request.Context(), account, c.Query("repository"), c.Query("last"))
			respondResult(c, page, refused)
		}
	}
}

func (g *Gateway) handleRegistryManifest(c *gin.Context) {
	if account, ok := g.registryAccount(c); ok {
		digest, refused := g.registries.TagDigest(c.Request.Context(), account, c.Query("repository"), c.Query("tag"))
		respondResult(c, gin.H{"digest": digest}, refused)
	}
}
