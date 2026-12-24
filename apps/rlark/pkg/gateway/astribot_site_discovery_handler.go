package gateway

import (
	"cmp"
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/discoveryscan"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// handleUpdateSiteDiscovery answers PUT /api/v1/station/site-network/sites/:site/discovery: the site's discovery
// settings, written on the version of the SiteNetwork the caller read. from must be a Hub of the network.
func (g *Gateway) handleUpdateSiteDiscovery(c *gin.Context) {
	var request discoveryscan.SettingsRequest
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	ctx, site := c.Request.Context(), c.Param("site")
	discovery, refused := request.Settings(site)
	if answerRefusal(c, refused) {
		return
	}
	network, previous, refused := g.networkWithDiscovery(ctx, request.ResourceVersion, site, discovery)
	if answerRefusal(c, refused) {
		return
	}
	classes, err := typedobject.List[stationv1alpha1.NodeClass](ctx, g.nodeClasses(), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, nodeClassRequestFailed, err)
		return
	}
	updated, err := typedobject.Update(ctx, g.siteNetworks(), network)
	if answerRefusal(c, refuse.Write(err, siteNetworkChanged)) {
		return
	}
	if err != nil {
		respondKubeError(c, siteNetworkUpdateFailed, err)
		return
	}
	log.FromContext(ctx).WithName("audit").WithValues("action", "update", "actor", actorOf(c), "site", site).
		WithValues(discoveryChange(previous, discovery)...).
		Info("site network discovery", "resourceVersion", request.ResourceVersion, "newResourceVersion", updated.ResourceVersion)
	c.JSON(http.StatusOK, siteNetworkViewOf(&updated, classes))
}

// discoveryChange is what the audit log says of a site's discovery before and after; one that is not there is empty.
func discoveryChange(previous, discovery *stationv1alpha1.SiteNetworkDiscovery) []any {
	none := &stationv1alpha1.SiteNetworkDiscovery{}
	before, after := cmp.Or(previous, none), cmp.Or(discovery, none)
	return []any{
		"beforeEnabled", before.Enabled, "beforeRanges", before.Ranges,
		"beforeIntervalSeconds", before.IntervalSeconds, "beforeFrom", discoverySourceString(before.From),
		"enabled", after.Enabled, "ranges", after.Ranges,
		"intervalSeconds", after.IntervalSeconds, "from", discoverySourceString(after.From),
	}
}

func discoverySourceString(from stationv1alpha1.SiteNetworkDiscoverySource) string {
	if from == (stationv1alpha1.SiteNetworkDiscoverySource{}) {
		return ""
	}
	return from.ClusterID + "/" + from.NodeName
}

// networkWithDiscovery is the SiteNetwork of the version the caller read with the site's discovery changed, not yet
// written, and what the discovery was. Its source must be of a cluster there is.
func (g *Gateway) networkWithDiscovery(
	ctx context.Context, version, site string, discovery *stationv1alpha1.SiteNetworkDiscovery,
) (*stationv1alpha1.SiteNetwork, *stationv1alpha1.SiteNetworkDiscovery, *refuse.Refusal) {
	network, err := typedobject.Get[stationv1alpha1.SiteNetwork](ctx, g.siteNetworks(), "default")
	if err != nil {
		return nil, nil, refuseKubeError(siteNetworkRequestFailed, err)
	}
	if network.ResourceVersion != version {
		return nil, nil, refuse.Conflict(siteNetworkChanged)
	}
	previous, refused := discoveryscan.Configure(&network, site, discovery)
	if refused != nil || discovery == nil {
		return &network, previous, refused
	}
	_, err = g.clusters().Get(ctx, discovery.From.ClusterID, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil, refuse.Invalid(discoveryscan.SourceRule)
	}
	if err != nil {
		return nil, nil, refuseKubeError("Cluster request failed", err)
	}
	return &network, previous, nil
}
