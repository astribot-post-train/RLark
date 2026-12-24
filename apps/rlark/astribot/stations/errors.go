package stations

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
)

// ErrorKind describes the failure without coupling station routes to Gateway error codes.
type ErrorKind int

const (
	InvalidQuery ErrorKind = iota
	Conflict
	NotFound
	UpstreamUnavailable
	InvalidRequest
	InvalidBody
	Forbidden
	RobotBusy
)

// refusal is why a request is not done, for a caller to answer in its own way.
type refusal struct {
	status  int
	kind    ErrorKind
	message string
	details map[string]any
}

func (refused *refusal) Error() string { return refused.message }

// ErrorResponder answers a request with the failure.
type ErrorResponder func(c *gin.Context, status int, kind ErrorKind, message string)

func (respond ErrorResponder) refusal(c *gin.Context, refused *refusal) {
	respond(c, refused.status, refused.kind, refused.message)
}

func refuse(status int, kind ErrorKind, message string) *refusal {
	return &refusal{status: status, kind: kind, message: message}
}

func badGateway(format string, args ...any) *refusal {
	return refuse(http.StatusBadGateway, UpstreamUnavailable, fmt.Sprintf(format, args...))
}
