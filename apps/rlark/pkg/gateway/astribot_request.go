package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

// refusal is a request refused for the state of what it is about, as it is answered.
type refusal struct {
	status        int
	code, message string
}

func (r *refusal) Error() string { return r.message }

func respondRefusal(c *gin.Context, refused *refusal) {
	respondError(c, refused.status, refused.code, refused.message)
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
