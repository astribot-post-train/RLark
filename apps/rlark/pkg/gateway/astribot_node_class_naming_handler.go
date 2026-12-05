package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// handleSetNodeClassNaming answers PUT /api/v1/station/node-classes/{name}/naming:
// how the machines of the class that join from then on are named. The NodeClass
// schema validates it, and a node that has a name keeps it.
func (g *Gateway) handleSetNodeClassNaming(c *gin.Context) {
	var naming map[string]interface{}
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &naming, false) {
		return
	}
	ctx, name := c.Request.Context(), c.Param("name")
	classes := g.stationClient.Resource(nodeClassGVR)
	class, err := classes.Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		if err = unstructured.SetNestedMap(class.Object, naming, "spec", "naming"); err == nil {
			class, err = classes.Update(ctx, class, metav1.UpdateOptions{FieldValidation: metav1.FieldValidationStrict})
		}
	}
	log.FromContext(ctx).WithName("audit").Info("node class naming", "action", "set", "actor", c.GetString(authSubjectKey), "class", name, "naming", naming, "set", err == nil)
	switch {
	case apierrors.IsNotFound(err):
		c.JSON(http.StatusNotFound, gin.H{"error": "no such NodeClass"})
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case apierrors.IsConflict(err):
		c.JSON(http.StatusConflict, gin.H{"error": "the NodeClass changed meanwhile; try again"})
	case err != nil:
		log.FromContext(ctx).Error(err, "set the naming of a NodeClass", "class", name)
		c.JSON(http.StatusBadGateway, gin.H{"error": "NodeClass request failed"})
	default:
		answer, _, _ := unstructured.NestedMap(class.Object, "spec", "naming")
		c.JSON(http.StatusOK, answer)
	}
}
