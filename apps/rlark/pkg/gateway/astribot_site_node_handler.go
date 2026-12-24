package gateway

import (
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

// siteNodesOfRequest resolves cluster_id and lists that cluster's site nodes.
func (g *Gateway) siteNodesOfRequest(c *gin.Context) ([]stations.SiteNode, bool) {
	clusterID, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return nil, false
	}
	results, err := stations.SiteNodes(c.Request.Context(), g.stationClient, clusterID, namespace)
	if err != nil {
		respondUnavailable(c, refuse.StationRequestFailed)
		return nil, false
	}
	c.Header("Cache-Control", "no-store")
	return results, true
}

// handleListSiteNodes answers GET /api/v1/site-nodes?cluster_id=&label=key=value:
// every site node of a cluster in one call, optionally those carrying a label.
func (g *Gateway) handleListSiteNodes(c *gin.Context) {
	results, ok := g.siteNodesOfRequest(c)
	if !ok {
		return
	}
	if key, value, found := strings.Cut(c.Query("label"), "="); found {
		results = slices.DeleteFunc(results, func(result stations.SiteNode) bool { return result.Labels[key] != value })
	}
	c.JSON(http.StatusOK, gin.H{"items": results})
}

// handleGetSiteNode answers GET /api/v1/site-nodes/:name?cluster_id=.
func (g *Gateway) handleGetSiteNode(c *gin.Context) {
	results, ok := g.siteNodesOfRequest(c)
	if !ok {
		return
	}
	index := slices.IndexFunc(results, func(result stations.SiteNode) bool { return result.NodeName == c.Param("name") })
	if index < 0 {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "site node not found")
		return
	}
	c.JSON(http.StatusOK, results[index])
}
