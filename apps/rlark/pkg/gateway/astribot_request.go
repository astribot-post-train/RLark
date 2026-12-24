package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// refusal is why a request is not carried out, as the handler answers it. The rules return it, so they are read without
// the HTTP around them.
type refusal struct {
	status                int
	code, message, reason string
}

func (r *refusal) Error() string { return r.message }

func respondRefusal(c *gin.Context, refused *refusal) {
	respondErrorFull(c, refused.status, refused.code, refused.reason, refused.message, nil)
}

func refuse(status int, code, message string) *refusal {
	return &refusal{status: status, code: code, message: message}
}

func refuseInvalid(message string) *refusal {
	return refuse(http.StatusBadRequest, CodeInvalidRequest, message)
}

func refuseConflict(message string) *refusal {
	return refuse(http.StatusConflict, CodeResourceConflict, message)
}

func refuseUnavailable(message string) *refusal {
	return refuse(http.StatusBadGateway, CodeUpstreamUnavailable, message)
}

// refuseLookup is why an object that was asked for by name is not there: 404 when there is none, 502 when it could not
// be read, nil without an error.
func refuseLookup(err error, missing, failed string) *refusal {
	switch {
	case err == nil:
		return nil
	case apierrors.IsNotFound(err):
		return refuse(http.StatusNotFound, CodeResourceNotFound, missing)
	}
	return refuseUnavailable(failed)
}

// refuseDelete is why an object was not deleted; nil when it was, or was gone already.
func refuseDelete(err error, code, message string) *refusal {
	if err == nil || apierrors.IsNotFound(err) {
		return nil
	}
	return refuse(http.StatusBadGateway, code, message)
}

// refuseKubeError is respondKubeError's answer.
func refuseKubeError(message string, err error) *refusal {
	status, code := kubeErrorStatus(err)
	return &refusal{status: status, code: code, message: message, reason: string(apierrors.ReasonForError(err))}
}

// bindJSON reads a request body whose unknown fields are ignored. On failure it has answered.
func bindJSON(c *gin.Context, into any) bool {
	if err := c.ShouldBindJSON(into); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return false
	}
	return true
}

// readOneJSON reads a request body that is one JSON object of into's fields, at most limit bytes. An empty body is
// io.EOF.
func readOneJSON(c *gin.Context, limit int64, into any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("trailing data after the JSON object")
	}
	return nil
}

// decodeOneJSON is readOneJSON, of a body that may be empty when emptyAllowed. On failure it has answered.
func decodeOneJSON(c *gin.Context, limit int64, into any, emptyAllowed bool) bool {
	err := readOneJSON(c, limit, into)
	if err == nil || err == io.EOF && emptyAllowed {
		return true
	}
	respondError(c, http.StatusBadRequest, CodeInvalidRequest, "the request must be one JSON object of the documented fields")
	return false
}
