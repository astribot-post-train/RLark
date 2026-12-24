package workflow

import (
	"errors"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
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

// respondProvisionError answers in the envelope of the cluster provisions.
func (g *Service) respondProvisionError(c *gin.Context, err error) {
	if refused := (*refusal)(nil); errors.As(err, &refused) {
		g.http.RespondError(c, refused.status, refused.kind, refused.message)
		return
	}
	g.http.RespondKubeError(c, err.Error(), err)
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
