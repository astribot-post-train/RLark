package gateway

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utiljson "k8s.io/apimachinery/pkg/util/json"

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

// handleGetSiteNetworkSpec answers GET /api/v1/station/site-network/spec.
func (g *Gateway) handleGetSiteNetworkSpec(c *gin.Context) {
	network, err := g.siteNetwork(c.Request.Context())
	if err != nil {
		respondKubeError(c, "SiteNetwork request failed", err)
		return
	}
	if network.GetName() == "" {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "SiteNetwork not found")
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
	if network.GetName() == "" {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "SiteNetwork not found")
		return
	}
	var changed []string
	for list, data := range map[string]json.RawMessage{"nodes": request.Nodes, "names": request.Names, "sites": request.Sites} {
		if data == nil {
			continue
		}
		var entries []any
		if err := utiljson.Unmarshal(data, &entries); err != nil || entries == nil {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, list+" must be a list")
			return
		}
		_ = unstructured.SetNestedSlice(network.Object, entries, "spec", list)
		changed = append(changed, list)
	}
	if len(changed) == 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "give nodes, names or sites")
		return
	}
	// The write is refused unless the object is still the one the caller read, and a field the schema does not have is
	// refused rather than dropped.
	network.SetResourceVersion(request.ResourceVersion)
	updated, err := g.stationClient.Resource(siteNetworkGVR).Namespace("station-system").Update(ctx, network, metav1.UpdateOptions{FieldValidation: metav1.FieldValidationStrict})
	switch {
	case apierrors.IsConflict(err):
		respondError(c, http.StatusConflict, CodeResourceConflict, "the SiteNetwork changed meanwhile; reload and try again")
		return
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	case err != nil:
		respondKubeError(c, "SiteNetwork update failed", err)
		return
	}
	log.FromContext(ctx).WithName("audit").Info("site network spec", "action", "update", "actor", c.GetString(authSubjectKey),
		"lists", changed, "resourceVersion", request.ResourceVersion, "newResourceVersion", updated.GetResourceVersion())
	c.JSON(http.StatusOK, siteNetworkListsOf(updated))
}
