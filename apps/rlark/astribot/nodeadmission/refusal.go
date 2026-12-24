package nodeadmission

import (
	"context"
	"errors"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// Refusal is what kind of reason an admission is refused for.
type Refusal int

const (
	// Invalid is a request that no admission can be made of.
	Invalid Refusal = iota
	// Conflict is a request the state of the admission does not allow.
	Conflict
	// Unavailable is a failure of the management API or of Station API.
	Unavailable
)

// Error is why the service did not do what it was asked.
type Error struct {
	Refusal Refusal
	err     error
}

func (e *Error) Error() string { return e.err.Error() }

// HTTPStatus is the status an HTTP handler answers the refusal with.
func (e *Error) HTTPStatus() int {
	switch e.Refusal {
	case Invalid:
		return http.StatusBadRequest
	case Conflict:
		return http.StatusConflict
	default:
		return http.StatusBadGateway
	}
}

func refuse(refusal Refusal, message string) *Error {
	return &Error{Refusal: refusal, err: errors.New(message)}
}

var errRetired = refuse(Conflict, "the admission is being retired")

func writeError(ctx context.Context, err error) *Error {
	switch {
	case err == nil:
		return nil
	case apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err):
		return refuse(Conflict, "the admission changed meanwhile; try again")
	case apierrors.IsInvalid(err):
		return refuse(Invalid, "the management plane rejected the admission")
	default:
		log.FromContext(ctx).Error(err, "write NodeAdmission")
		return refuse(Unavailable, "NodeAdmission request failed")
	}
}
