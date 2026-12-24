package gateway

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/sitenetwork"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

func (g *Gateway) handleGetSiteNetwork(c *gin.Context) {
	_, network, refused := g.siteNetwork(c.Request.Context())
	if answerRefusal(c, refused) {
		return
	}
	classes, err := typedobject.List[stationv1alpha1.NodeClass](c.Request.Context(), g.nodeClasses(), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, refuse.NodeClassRequestFailed, err)
		return
	}
	c.JSON(http.StatusOK, sitenetwork.ViewOf(network, classes))
}

const siteNetworkChanged = "the SiteNetwork changed meanwhile; reload and try again"

// siteNetwork reads the one SiteNetwork, as it is stored and as its type.
func (g *Gateway) siteNetwork(ctx context.Context) (*unstructured.Unstructured, *stationv1alpha1.SiteNetwork, *refuse.Refusal) {
	stored, err := g.siteNetworks().Get(ctx, stationresource.SiteNetworkName, metav1.GetOptions{})
	if err != nil {
		return nil, nil, refuseKubeError("SiteNetwork request failed", err)
	}
	network, err := typedobject.Decode[stationv1alpha1.SiteNetwork](stored)
	if err != nil {
		return nil, nil, refuseKubeError("SiteNetwork request failed", err)
	}
	return stored, &network, nil
}

// siteNetworkWriteRefusal is why the SiteNetwork was not written, nil when it was.
func siteNetworkWriteRefusal(err error) *refuse.Refusal {
	if refused := refuse.Write(err, siteNetworkChanged); refused != nil || err == nil {
		return refused
	}
	return refuseKubeError("SiteNetwork update failed", err)
}
