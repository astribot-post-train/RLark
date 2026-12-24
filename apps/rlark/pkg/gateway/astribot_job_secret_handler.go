package gateway

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/api/errors"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/jobsecret"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

// managementSecrets holds what RLark keeps in Secrets of its own.
func (g *Gateway) managementSecrets() corev1client.SecretInterface {
	return g.rawClient.CoreV1().Secrets(g.managementNamespace())
}

func (g *Gateway) jobSecrets() jobsecret.Store {
	return jobsecret.Store{Secrets: g.managementSecrets(), Namespace: g.managementNamespace()}
}

// jobSecretError is what a request for a job secret is told of a failure.
func jobSecretError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.IsAlreadyExists(err):
		return refuse.New(http.StatusConflict, refuse.InvalidRequest, "a secret of this name exists")
	case errors.IsNotFound(err):
		return refuse.New(http.StatusNotFound, "", "secret not found")
	}
	return fmt.Errorf("job secret: %w", err)
}

func (g *Gateway) createJobSecret(c *gin.Context) {
	var secret jobsecret.Secret
	if !bindJSON(c, &secret) {
		return
	}
	err := g.jobSecrets().Create(c.Request.Context(), actorOf(c), secret)
	respondDone(c, http.StatusCreated, gin.H{"success": true, "name": strings.TrimSpace(secret.Name)}, jobSecretError(err))
}

func (g *Gateway) updateJobSecret(c *gin.Context) {
	var secret jobsecret.Secret
	if !bindJSON(c, &secret) {
		return
	}
	secret.Name = c.Param("name")
	err := g.jobSecrets().Update(c.Request.Context(), secret)
	respondDone(c, http.StatusOK, gin.H{"success": true, "name": secret.Name}, jobSecretError(err))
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
	err := g.jobSecrets().Delete(c.Request.Context(), c.Param("name"))
	respondDone(c, http.StatusOK, gin.H{"success": true}, jobSecretError(err))
}
