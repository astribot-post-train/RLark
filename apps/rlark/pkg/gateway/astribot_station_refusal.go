package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// stationRefusal is why a request on the site's records is not carried out, as the handler answers it. The rules
// return it, so they are read without the HTTP around them.
type stationRefusal struct {
	status                int
	code, reason, message string
}

func (refused *stationRefusal) answer(c *gin.Context) {
	respondErrorFull(c, refused.status, refused.code, refused.reason, refused.message, nil)
}

func refuseInvalid(message string) *stationRefusal {
	return &stationRefusal{status: http.StatusBadRequest, code: CodeInvalidRequest, message: message}
}

func refuseConflict(message string) *stationRefusal {
	return &stationRefusal{status: http.StatusConflict, code: CodeResourceConflict, message: message}
}

func refuseUnavailable(message string) *stationRefusal {
	return &stationRefusal{status: http.StatusBadGateway, code: CodeUpstreamUnavailable, message: message}
}

// refuseKubeError is respondKubeError's answer.
func refuseKubeError(message string, err error) *stationRefusal {
	status, code := kubeErrorStatus(err)
	return &stationRefusal{status: status, code: code, reason: string(apierrors.ReasonForError(err)), message: message}
}
