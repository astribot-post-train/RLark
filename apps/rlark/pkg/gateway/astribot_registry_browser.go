package gateway

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
)

// registryAccount is the stored account of the registry the request names. On failure it has answered.
func (g *Gateway) registryAccount(c *gin.Context) (account registry.Account, ok bool) {
	id := c.Param("id")
	if validateImageRegistryID(id) != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid registry ID")
		return account, false
	}
	var stored storedImageRegistryCredential
	secret, err := getImageRegistrySecret(c.Request.Context(), g.rawClient, g.managementNamespace(), id)
	switch {
	case apierrors.IsNotFound(err):
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "image registry not found")
	case err != nil:
		respondError(c, http.StatusInternalServerError, CodeInternalError, "cannot read image registry")
	case json.Unmarshal(secret.Data[common.ImageRegistryCredentialDataKey], &stored) != nil:
		respondError(c, http.StatusInternalServerError, CodeInternalError, "invalid image registry data")
	default:
		return registry.Account{Registry: stored.Registry, Username: stored.Username, Password: stored.Password}, true
	}
	return account, false
}

func (g *Gateway) handleRegistryRepositories(c *gin.Context) {
	if account, ok := g.registryAccount(c); ok {
		page, refused := g.registries.Repositories(c.Request.Context(), account, c.Query("last"))
		respondResult(c, page, refused)
	}
}

func (g *Gateway) handleRegistryTags(c *gin.Context) {
	if account, ok := g.registryAccount(c); ok {
		page, refused := g.registries.Tags(c.Request.Context(), account, c.Query("repository"), c.Query("last"))
		respondResult(c, page, refused)
	}
}

func (g *Gateway) handleRegistryTagDetails(c *gin.Context) {
	if account, ok := g.registryAccount(c); ok {
		page, refused := g.registries.TagDetails(c.Request.Context(), account, c.Query("repository"), c.Query("last"))
		respondResult(c, page, refused)
	}
}

func (g *Gateway) handleRegistryManifest(c *gin.Context) {
	if account, ok := g.registryAccount(c); ok {
		digest, refused := g.registries.TagDigest(c.Request.Context(), account, c.Query("repository"), c.Query("tag"))
		respondResult(c, gin.H{"digest": digest}, refused)
	}
}
