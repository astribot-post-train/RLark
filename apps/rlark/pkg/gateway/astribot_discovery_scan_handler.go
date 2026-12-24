package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/util/validation"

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
	site, ok := scannedSite(c)
	if !ok {
		return
	}
	last, err := g.discoveryScans().Last(c.Request.Context(), site)
	if err != nil {
		respondFailure(c, discoveryScanFailed, err)
		return
	}
	c.JSON(http.StatusOK, last)
}

// handleStartDiscoveryScan answers POST /api/v1/station/site-network/sites/:site/scan: it starts a scan under the
// request's ID, or answers with the one that is running or has the ID.
func (g *Gateway) handleStartDiscoveryScan(c *gin.Context) {
	site, ok := scannedSite(c)
	if !ok {
		return
	}
	var request struct {
		ID string `json:"id"`
	}
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	if id, err := uuid.Parse(request.ID); err != nil || id.Version() != 4 || id.String() != request.ID {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "id must be a canonical version-4 UUID")
		return
	}
	ctx := c.Request.Context()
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

// scannedSite is the site the request names. On failure it has answered.
func scannedSite(c *gin.Context) (string, bool) {
	site := c.Param("site")
	if len(validation.IsDNS1123Label(site)) != 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "site must be a DNS label")
		return "", false
	}
	return site, true
}
