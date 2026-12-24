package gateway

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// handleSetNodeDisplayName answers PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/display-name: the one way a Node's
// spec.displayName is set, or cleared with an empty name. The name is unique among all Nodes' display names and names in
// every namespace; metadata.name, which Jobs, Stations and SiteNetwork key on, never changes.
func (g *Gateway) handleSetNodeDisplayName(c *gin.Context) {
	displayName, ok := validateDisplayName(c)
	if !ok {
		return
	}
	ctx, name, namespace := c.Request.Context(), c.Param("name"), c.Query("namespace")
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return
	}
	nodes := g.accessors["nodes"]
	existing, found := nodeOf(c, nodes, namespace, name)
	if !found {
		return
	}
	displayNameMu.Lock()
	defer displayNameMu.Unlock()
	// null takes the field away: the CRD refuses an empty display name.
	var value any
	if displayName != "" {
		if answerRefusal(c, g.nodeDisplayNameUsed(ctx, namespace, name, displayName)) {
			return
		}
		value = displayName
	}
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"displayName": value}})
	result, err := nodes.patch(ctx, namespace, name, patch)
	log.FromContext(ctx).WithName("audit").Info("node display name", "action", "set", "actor", actorOf(c),
		"namespace", namespace, "node", name, "was", existing.Spec.DisplayName, "now", displayName, "set", err == nil)
	if err != nil {
		respondCreateError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// nodeDisplayNameUsed refuses a display name that another Node of any cluster shows.
func (g *Gateway) nodeDisplayNameUsed(ctx context.Context, namespace, name, displayName string) *refuse.Refusal {
	nodes, err := g.accessors["nodes"].list(ctx, metav1.NamespaceAll, metav1.ListOptions{})
	if err != nil {
		return refuseKubeError(err.Error(), err)
	}
	var shown []shownNames
	for _, node := range nodes.(*rlarkv1alpha1.NodeList).Items {
		shown = append(shown, shownNames{id: node.Namespace + "/" + node.Name, name: node.Name, displayName: node.Spec.DisplayName})
	}
	if err := displayNameFree(displayName, namespace+"/"+name, shown); err != nil {
		return &refuse.Refusal{Status: http.StatusConflict, Message: err.Error(), Details: displayNameConflict(err)}
	}
	return nil
}
