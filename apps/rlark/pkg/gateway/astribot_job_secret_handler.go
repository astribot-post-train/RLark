package gateway

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/api/errors"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/jobsecret"
)

// managementSecrets holds what RLark keeps in Secrets of its own.
func (g *Gateway) managementSecrets() corev1client.SecretInterface {
	return g.rawClient.CoreV1().Secrets(g.managementNamespace())
}

func (g *Gateway) jobSecrets() jobsecret.Store {
	return jobsecret.Store{Secrets: g.managementSecrets(), Namespace: g.managementNamespace()}
}

func respondJobSecretError(c *gin.Context, err error) {
	switch {
	case errors.IsAlreadyExists(err):
		respondError(c, http.StatusConflict, CodeInvalidRequest, "a secret of this name exists")
	case errors.IsNotFound(err):
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "secret not found")
	default:
		respondFailure(c, fmt.Sprintf("job secret: %v", err), err)
	}
}

func (g *Gateway) createJobSecret(c *gin.Context) {
	var secret jobsecret.Secret
	if !bindJSON(c, &secret) {
		return
	}
	if err := g.jobSecrets().Create(c.Request.Context(), c.GetString(authSubjectKey), secret); err != nil {
		respondJobSecretError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "name": strings.TrimSpace(secret.Name)})
}

func (g *Gateway) updateJobSecret(c *gin.Context) {
	var secret jobsecret.Secret
	if !bindJSON(c, &secret) {
		return
	}
	secret.Name = c.Param("name")
	if err := g.jobSecrets().Update(c.Request.Context(), secret); err != nil {
		respondJobSecretError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "name": secret.Name})
}

func (g *Gateway) listJobSecrets(c *gin.Context) {
	items, err := g.jobSecrets().List(c.Request.Context())
	if err != nil {
		respondKubeError(c, fmt.Sprintf("list job secrets: %v", err), err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

func (g *Gateway) deleteJobSecret(c *gin.Context) {
	if err := g.jobSecrets().Delete(c.Request.Context(), c.Param("name")); err != nil {
		respondJobSecretError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}
