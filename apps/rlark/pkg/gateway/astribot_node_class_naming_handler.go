package gateway

import (
	"cmp"
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// handleSetNodeClassNaming answers PUT /api/v1/station/node-classes/{name}/naming: how the machines of the class that
// join from then on are named. The NodeClass schema validates it, and a node that has a name keeps it.
func (g *Gateway) handleSetNodeClassNaming(c *gin.Context) {
	var naming map[string]any
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &naming, false) {
		return
	}
	ctx, name := c.Request.Context(), c.Param("name")
	class, err := g.setNodeClassNaming(ctx, name, naming)
	log.FromContext(ctx).WithName("audit").Info("node class naming", "action", "set",
		"actor", actorOf(c), "class", name, "naming", naming, "set", err == nil)
	refused := cmp.Or(refuse.Write(err, "the NodeClass changed meanwhile; try again"),
		refuse.Lookup(err, "no such NodeClass", refuse.NodeClassRequestFailed))
	if answerRefusal(c, refused) {
		if refused.Status == http.StatusBadGateway {
			log.FromContext(ctx).Error(err, "set the naming of a NodeClass", "class", name)
		}
		return
	}
	answer, _, _ := unstructured.NestedMap(class.Object, "spec", "naming")
	c.JSON(http.StatusOK, answer)
}

func (g *Gateway) setNodeClassNaming(ctx context.Context, name string, naming map[string]any) (*unstructured.Unstructured, error) {
	class, err := g.nodeClasses().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if err := unstructured.SetNestedMap(class.Object, naming, "spec", "naming"); err != nil {
		return nil, err
	}
	return g.nodeClasses().Update(ctx, class, metav1.UpdateOptions{FieldValidation: metav1.FieldValidationStrict})
}
