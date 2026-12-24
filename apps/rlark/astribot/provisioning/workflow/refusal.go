package workflow

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

// refusal is why a request is not done, with the HTTP status that says it. Any other error of a request is the
// management API's, whose status is that error's own.
type refusal struct {
	status        int
	code, message string
}

func (r *refusal) Error() string { return r.message }

// respondProvisionError answers in the envelope of the cluster provisions; a refusal's code is the envelope's.
func (g *Service) respondProvisionError(c *gin.Context, err error) {
	if refused := (*refusal)(nil); errors.As(err, &refused) {
		g.http.RespondError(c, refused.status, refused.code, refused.message)
		return
	}
	g.http.RespondKubeError(c, err.Error(), err)
}

// respondJoinError answers in the envelope of the node joins; a refusal's code is its reason, when it has one.
func (g *Service) respondJoinError(c *gin.Context, err error) {
	refused := (*refusal)(nil)
	if !errors.As(err, &refused) {
		g.http.RespondKubeError(c, err.Error(), err)
		return
	}
	body := gin.H{"error": refused.message}
	if refused.code != "" {
		body["reason"] = refused.code
	}
	c.JSON(refused.status, body)
}

func joinConflict(message string) error {
	return &refusal{status: http.StatusConflict, message: message}
}
