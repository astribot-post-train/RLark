package gateway

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utiljson "k8s.io/apimachinery/pkg/util/json"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// maxSiteNetworkSpecBytes is more than the largest lists the SiteNetwork's schema takes.
const maxSiteNetworkSpecBytes = 1 << 20

// siteNetworkLists are the lists of the SiteNetwork's spec an administrator declares, as the spec has them.
type siteNetworkLists struct {
	ResourceVersion string          `json:"resourceVersion"`
	Nodes           json.RawMessage `json:"nodes,omitempty"`
	Names           json.RawMessage `json:"names,omitempty"`
	Sites           json.RawMessage `json:"sites,omitempty"`
}

func siteNetworkListsOf(network *unstructured.Unstructured) gin.H {
	view := gin.H{"resourceVersion": network.GetResourceVersion()}
	for _, list := range []string{"nodes", "names", "sites"} {
		entries, _, _ := unstructured.NestedSlice(network.Object, "spec", list)
		if entries == nil {
			entries = []any{}
		}
		view[list] = entries
	}
	return view
}

// replaceIn puts each list given in the place of the spec's and names them.
func (lists siteNetworkLists) replaceIn(network *unstructured.Unstructured) (changed []string, refused *refuse.Refusal) {
	for list, data := range map[string]json.RawMessage{"nodes": lists.Nodes, "names": lists.Names, "sites": lists.Sites} {
		if data == nil {
			continue
		}
		var entries []any
		if err := utiljson.Unmarshal(data, &entries); err != nil || entries == nil {
			return nil, refuse.Invalid(list + " must be a list")
		}
		_ = unstructured.SetNestedSlice(network.Object, entries, "spec", list)
		changed = append(changed, list)
	}
	if len(changed) == 0 {
		return nil, refuse.Invalid("give nodes, names or sites")
	}
	return changed, nil
}

// handleGetSiteNetworkSpec answers GET /api/v1/station/site-network/spec.
func (g *Gateway) handleGetSiteNetworkSpec(c *gin.Context) {
	network, err := g.siteNetwork(c.Request.Context())
	if err != nil {
		respondKubeError(c, "SiteNetwork request failed", err)
		return
	}
	c.JSON(http.StatusOK, siteNetworkListsOf(network))
}

// handleUpdateSiteNetworkSpec answers PUT /api/v1/station/site-network/spec: each list given takes the place of the
// spec's, in one write of the version the caller read. What a list holds is the SiteNetwork's schema's to check.
func (g *Gateway) handleUpdateSiteNetworkSpec(c *gin.Context) {
	var request siteNetworkLists
	if !decodeOneJSON(c, maxSiteNetworkSpecBytes, &request, false) {
		return
	}
	if request.ResourceVersion == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "resourceVersion is required")
		return
	}
	ctx := c.Request.Context()
	network, err := g.siteNetwork(ctx)
	if err != nil {
		respondKubeError(c, "SiteNetwork request failed", err)
		return
	}
	changed, refused := request.replaceIn(network)
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	// The write is refused unless the object is still the one the caller read, and a field the schema does not have is
	// refused rather than dropped.
	network.SetResourceVersion(request.ResourceVersion)
	updated, err := g.siteNetworks().Update(ctx, network, metav1.UpdateOptions{FieldValidation: metav1.FieldValidationStrict})
	switch {
	case apierrors.IsConflict(err):
		respondError(c, http.StatusConflict, CodeResourceConflict, siteNetworkChanged)
		return
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	case err != nil:
		respondKubeError(c, siteNetworkUpdateFailed, err)
		return
	}
	log.FromContext(ctx).WithName("audit").Info("site network spec", "action", "update", "actor", c.GetString(authSubjectKey),
		"lists", changed, "resourceVersion", request.ResourceVersion, "newResourceVersion", updated.GetResourceVersion())
	c.JSON(http.StatusOK, siteNetworkListsOf(updated))
}
