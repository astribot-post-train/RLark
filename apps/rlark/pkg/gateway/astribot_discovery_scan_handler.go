package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/rlinf/rlark/apps/rlark/astribot/discoveryscan"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

const discoveryScanFailed = "Site discovery scan request failed"

func (g *Gateway) discoveryScans() discoveryscan.Service {
	return discoveryscan.Service{SiteNetworks: g.siteNetworks(), Enrollments: g.enrollments("")}
}

// handleGetDiscoveryScan answers GET /api/v1/station/site-network/sites/:site/scan: the site's last scan, null when it
// has none.
func (g *Gateway) handleGetDiscoveryScan(c *gin.Context) {
	last, err := g.discoveryScans().Last(c.Request.Context(), c.Param("site"))
	if err != nil {
		respondFailure(c, discoveryScanFailed, err)
		return
	}
	c.JSON(http.StatusOK, last)
}

// handleStartDiscoveryScan answers POST /api/v1/station/site-network/sites/:site/scan: it starts a scan under the
// request's ID, or answers with the one that is running or has the ID.
func (g *Gateway) handleStartDiscoveryScan(c *gin.Context) {
	var request struct {
		ID string `json:"id"`
	}
	if !decodeOneJSON(c, maxRequestBytes, &request, false) {
		return
	}
	if id, err := uuid.Parse(request.ID); err != nil || id.Version() != 4 || id.String() != request.ID {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "id must be a canonical version-4 UUID")
		return
	}
	ctx, site := c.Request.Context(), c.Param("site")
	result, created, err := g.discoveryScans().Start(ctx, site, request.ID)
	if err != nil {
		respondFailure(c, discoveryScanFailed, err)
		return
	}
	if created {
		log.FromContext(ctx).WithName("audit").Info("site discovery scan started",
			"actor", actorOf(c), "site", site, "scan", result.ID)
	}
	status := http.StatusOK
	if result.Phase == "Running" {
		status = http.StatusAccepted
	}
	c.JSON(status, result)
}
