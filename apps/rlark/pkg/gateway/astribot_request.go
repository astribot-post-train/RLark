package gateway

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// refusalCodes are the codes of the refusals whose status says it all.
var refusalCodes = map[int]string{
	http.StatusBadRequest:          CodeInvalidRequest,
	http.StatusForbidden:           CodeForbidden,
	http.StatusNotFound:            CodeResourceNotFound,
	http.StatusConflict:            CodeResourceConflict,
	http.StatusUnprocessableEntity: CodeInvalidRequest,
	http.StatusBadGateway:          CodeUpstreamUnavailable,
	http.StatusServiceUnavailable:  CodeUpstreamUnavailable,
	http.StatusInternalServerError: CodeInternalError,
}

// validNodeKey says whether a Node can have the namespace and name.
func validNodeKey(namespace, name string) bool {
	return len(validation.IsDNS1123Subdomain(name)) == 0 && len(validation.IsDNS1123Label(namespace)) == 0
}

func actorOf(c *gin.Context) string { return c.GetString(authSubjectKey) }

func respondRefusal(c *gin.Context, refused *refuse.Refusal) {
	respondErrorFull(c, refused.Status, cmp.Or(refused.Code, refusalCodes[refused.Status]), refused.AnswerReason, refused.Message, refused.Details)
}

// answerRefusal answers the request when it is refused, and says whether it was.
func answerRefusal(c *gin.Context, refused *refuse.Refusal) bool {
	if refused != nil {
		respondRefusal(c, refused)
	}
	return refused != nil
}

// respondResult answers what the request asked for, or why it is refused.
func respondResult(c *gin.Context, result any, refused *refuse.Refusal) {
	if !answerRefusal(c, refused) {
		c.JSON(http.StatusOK, result)
	}
}

// respondUnavailable answers a failure of what the request needs asked.
func respondUnavailable(c *gin.Context, message string) {
	respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, message)
}

// respondFailure answers a refusal as it says, and any other error as the management API's, with the message.
func respondFailure(c *gin.Context, message string, err error) {
	if refused, ok := errors.AsType[*refuse.Refusal](err); ok {
		respondRefusal(c, refused)
		return
	}
	respondKubeError(c, message, err)
}

// respondErr is respondFailure in the error's own words.
func respondErr(c *gin.Context, err error) { respondFailure(c, err.Error(), err) }

// respondDone answers what was done, or why it was not.
func respondDone(c *gin.Context, status int, result any, err error) {
	if err != nil {
		respondErr(c, err)
		return
	}
	c.JSON(status, result)
}

// objectNamed reads the object, a what, that the request names. On failure it has answered.
func objectNamed[T any](
	c *gin.Context, what string, get func(context.Context, string, metav1.GetOptions) (*T, error),
) (*T, bool) {
	object, err := get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, "get "+what+": "+err.Error(), err)
	}
	return object, err == nil
}

// refuseKubeError is respondKubeError's answer.
func refuseKubeError(message string, err error) *refuse.Refusal {
	status, code := kubeErrorStatus(err)
	return &refuse.Refusal{Status: status, Code: code, Message: message, AnswerReason: string(apierrors.ReasonForError(err))}
}

// bindJSON reads a request body whose unknown fields are ignored. On failure it has answered.
func bindJSON(c *gin.Context, into any) bool {
	if err := c.ShouldBindJSON(into); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return false
	}
	return true
}

// postJSON posts a JSON body with the client.
func postJSON(ctx context.Context, client *http.Client, address string, body io.Reader, headers map[string]string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	return client.Do(request)
}

// What decodeOneJSON reads of a request body at most; a request that may name many machines has more.
const maxRequestBytes, maxMachinesRequestBytes = 16 << 10, 64 << 10

// decodeOneJSON reads a request body that is one JSON object of into's fields, at most limit bytes (or nothing, when
// emptyAllowed). On failure it has answered.
func decodeOneJSON(c *gin.Context, limit int64, into any, emptyAllowed bool) bool {
	err := httpjson.Decode(c.Writer, c.Request, limit, into)
	if err == nil || err == io.EOF && emptyAllowed {
		return true
	}
	respondError(c, http.StatusBadRequest, CodeInvalidRequest, "the request must be one JSON object of the documented fields")
	return false
}
