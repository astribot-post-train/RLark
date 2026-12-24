package gateway

import (
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// A Node's robot power, its robot claim and its display name are set through their own endpoints, which check and
// audit them. The generic Node update and patch may not change them; each answers the request when it refuses.

// nodeOf is the Node of the name. On failure it has answered.
func nodeOf(c *gin.Context, nodes *resourceAccessor, namespace, name string) (*rlarkiov1alpha1.Node, bool) {
	node, err := resultAs[*rlarkiov1alpha1.Node](nodes.get(c.Request.Context(), namespace, name, metav1.GetOptions{}))
	if err != nil {
		respondKubeError(c, err.Error(), err)
	}
	return node, err == nil
}

// nodeUpdateAllowed: a Node's new object keeps the stored power, claim and display name.
func nodeUpdateAllowed(c *gin.Context, a *resourceAccessor, namespace, name string, body []byte) bool {
	existing, found := nodeOf(c, a, namespace, name)
	if !found {
		return false
	}
	if reason := stations.ControlUpdateConflict(existing, body); reason != "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, reason)
		return false
	}
	value, _ := displayNameIn(body)
	return displayNameKept(c, existing, value)
}

// nodePatchAllowed: a Node's patch names neither power nor claim, and names the display name only as it is.
func nodePatchAllowed(c *gin.Context, a *resourceAccessor, namespace, name string, body []byte) bool {
	if reason := stations.ControlPatchConflict(body); reason != "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, reason)
		return false
	}
	value, named := displayNameIn(body)
	if !named {
		return true
	}
	existing, found := nodeOf(c, a, namespace, name)
	if !found {
		return false
	}
	return displayNameKept(c, existing, value)
}

func displayNameKept(c *gin.Context, node *rlarkiov1alpha1.Node, value string) bool {
	if value != node.Spec.DisplayName {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest,
			"a Node's spec.displayName is set with PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/display-name")
		return false
	}
	return true
}
