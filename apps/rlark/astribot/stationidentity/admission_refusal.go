package stationidentity

import (
	"context"
	"errors"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// AdmissionRefusal is what kind of reason an admission is refused for.
type AdmissionRefusal int

const (
	// AdmissionInvalid is a request that no admission can be made of.
	AdmissionInvalid AdmissionRefusal = iota
	// AdmissionConflict is a request the state of the admission does not allow.
	AdmissionConflict
	// AdmissionUnavailable is a failure of the management API or of Station API.
	AdmissionUnavailable
)

// AdmissionError is why the service did not do what it was asked.
type AdmissionError struct {
	Refusal AdmissionRefusal
	err     error
}

func (e *AdmissionError) Error() string { return e.err.Error() }

// HTTPStatus is the status an HTTP handler answers the refusal with.
func (e *AdmissionError) HTTPStatus() int {
	switch e.Refusal {
	case AdmissionInvalid:
		return http.StatusBadRequest
	case AdmissionConflict:
		return http.StatusConflict
	default:
		return http.StatusBadGateway
	}
}

func refuseAdmission(refusal AdmissionRefusal, message string) *AdmissionError {
	return &AdmissionError{Refusal: refusal, err: errors.New(message)}
}

var errAdmissionRetired = refuseAdmission(AdmissionConflict, "the admission is being retired")

func nodeAdmissionWriteError(ctx context.Context, err error) *AdmissionError {
	switch {
	case err == nil:
		return nil
	case apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err):
		return refuseAdmission(AdmissionConflict, "the admission changed meanwhile; try again")
	case apierrors.IsInvalid(err):
		return refuseAdmission(AdmissionInvalid, "the management plane rejected the admission")
	default:
		log.FromContext(ctx).Error(err, "write NodeAdmission")
		return refuseAdmission(AdmissionUnavailable, "NodeAdmission request failed")
	}
}
