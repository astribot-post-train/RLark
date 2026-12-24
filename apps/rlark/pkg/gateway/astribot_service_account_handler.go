package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/rlinf/rlark/apps/rlark/astribot/serviceaccount"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

const (
	serviceAccountTokenPrefix = serviceaccount.TokenPrefix
	serviceAccountSubject     = "service-account:"
)

func (g *Gateway) serviceAccounts() serviceaccount.Store {
	return serviceaccount.Store{Secrets: g.managementSecrets(), Namespace: g.managementNamespace(), JobSecrets: g.jobSecrets()}
}

// authenticateServiceAccount accepts a bearer token of a service account. Its tenants become the request's scope
// directly: a service account is not in the user directory. On false it has answered.
func (g *Gateway) authenticateServiceAccount(c *gin.Context, token string) bool {
	account, err := g.serviceAccounts().Authenticate(c.Request.Context(), token)
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid or revoked service account token")
		return false
	}
	if err != nil {
		log.FromContext(c.Request.Context()).Error(err, "read the service account of a request", "name", account.Name)
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "the service account cannot be read now")
		return false
	}
	c.Set(authSubjectKey, serviceAccountSubject+account.Name)
	c.Set(authRoleKey, account.Role)
	if account.Role != roleAdmin {
		c.Set(tenantScopeContextKey, tenantScope{tenants: account.TenantIDs})
	}
	return true
}

func (g *Gateway) createServiceAccount(c *gin.Context) {
	var request serviceaccount.Request
	if !bindJSON(c, &request) {
		return
	}
	issued, err := g.serviceAccounts().Create(c.Request.Context(), actorOf(c), request)
	if err != nil {
		respondFailure(c, err.Error(), err)
		return
	}
	c.JSON(http.StatusCreated, issued)
}

func (g *Gateway) rotateServiceAccountToken(c *gin.Context) {
	issued, err := g.serviceAccounts().Rotate(c.Request.Context(), actorOf(c), c.Param("name"))
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	c.JSON(http.StatusOK, issued)
}

func (g *Gateway) listServiceAccounts(c *gin.Context) {
	accounts, err := g.serviceAccounts().List(c.Request.Context())
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": accounts})
}

func (g *Gateway) deleteServiceAccount(c *gin.Context) {
	if err := g.serviceAccounts().Delete(c.Request.Context(), c.Param("name")); err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}
