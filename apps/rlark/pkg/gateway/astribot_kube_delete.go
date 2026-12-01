package gateway

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// deleteArchived answers the delete of an object the management API no longer has and the persistence backend does
// (an archived Job): the record goes, 200. The tenant is the record's, the only place it survives. It reports false
// for anything else, which the generic delete answers.
func (g *Gateway) deleteArchived(c *gin.Context, a *resourceAccessor, resource, namespace, name string) bool {
	if g.persistenceBackend == nil {
		return false
	}
	ctx := c.Request.Context()
	if _, err := a.get(ctx, namespace, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		return false
	}
	record, err := g.persistenceBackend.Load(ctx, resource, namespace, name)
	if err != nil {
		return false
	}
	var archived map[string]any
	if err := json.Unmarshal(record.Raw, &archived); err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to read the archived object")
		return true
	}
	scope, ok := g.tenantScopeFor(c, resource)
	if !ok || !authorizeTenantObject(c, scope, tenantIDOfMap(archived)) {
		return true
	}
	if err := g.persistenceBackend.Delete(ctx, resource, namespace, name); err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
		return true
	}
	c.Status(http.StatusOK)
	return true
}
