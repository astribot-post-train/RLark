package workflow

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ErrorKind describes a failure without coupling the workflows to the Gateway's error codes.
type ErrorKind int

const (
	Conflict ErrorKind = iota
	AlreadyExists
	InvalidRequest
	NotConfigured
)

// refusal is why a request is not done, with the HTTP status that says it. Any other error of a request is the
// management API's, whose status is that error's own. The envelope of the cluster provisions says the kind, that of the
// node joins the reason, when there is one.
type refusal struct {
	status          int
	kind            ErrorKind
	reason, message string
}

func (r *refusal) Error() string { return r.message }

// conflict refuses what the objects as they are now do not allow.
func conflict(message string) error {
	return &refusal{status: http.StatusConflict, kind: Conflict, message: message}
}

// retryRefusal is why a run, which what names, does not go on from the stage it stopped at, if it does not.
func retryRefusal(what string, phase rlarkv1alpha1.ClusterProvisionPhase, stage string, stages []string) error {
	if phase != rlarkv1alpha1.ClusterProvisionFailed {
		return conflict(what + " is " + string(phase) + ": only a stopped one is retried")
	}
	// The record's stage is of the Gateway that wrote it: one this Gateway has no work for cannot be gone on from.
	if !slices.Contains(stages, stage) {
		return conflict("the recorded stage of " + what + " is invalid")
	}
	return nil
}

// readNamed reads the object of kind the request names; when it is not read, the request is answered and found is false.
func readNamed[T any](
	g *Service, c *gin.Context, kind string, get func(context.Context, string, metav1.GetOptions) (T, error),
) (object T, found bool) {
	object, err := get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "get "+kind+": "+err.Error(), err)
	}
	return object, err == nil
}

// respondProvisionError answers in the envelope of the cluster provisions; a code that is refused, in that of the node
// admissions.
func (g *Service) respondProvisionError(c *gin.Context, err error) {
	var refused *refusal
	var codeRefused *nodeadmission.Error
	switch {
	case errors.As(err, &refused):
		g.http.RespondError(c, refused.status, refused.kind, refused.message)
	case errors.As(err, &codeRefused):
		c.JSON(codeRefused.HTTPStatus(), gin.H{"error": codeRefused.Error()})
	default:
		g.http.RespondKubeError(c, err.Error(), err)
	}
}

// respondJoinError answers in the envelope of the node joins.
func (g *Service) respondJoinError(c *gin.Context, err error) {
	refused := (*refusal)(nil)
	if !errors.As(err, &refused) {
		g.http.RespondKubeError(c, err.Error(), err)
		return
	}
	body := gin.H{"error": refused.message}
	if refused.reason != "" {
		body["reason"] = refused.reason
	}
	c.JSON(refused.status, body)
}
