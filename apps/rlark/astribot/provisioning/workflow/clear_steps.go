package workflow

import (
	"fmt"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// clearSteps are what the clear of a making or a join has done so far, a line a step: they are answered also when it
// stops on the way.
type clearSteps []string

func (s *clearSteps) did(format string, args ...any) {
	*s = append(*s, fmt.Sprintf(format, args...))
}

// clearStoppedStatus is the HTTP status of a clear that err stopped.
func clearStoppedStatus(err error) int {
	if apierrors.IsConflict(err) {
		return http.StatusConflict
	}
	return http.StatusBadGateway
}
