package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/classaccess"
)

func (g *Gateway) classAccess() classaccess.Service {
	return classaccess.Service{NodeClasses: g.nodeClasses(), Secrets: g.jobSecrets()}
}

// handleGetNodeClassAccess answers GET /api/v1/station/node-classes/{name}/access.
func (g *Gateway) handleGetNodeClassAccess(c *gin.Context) {
	access, refused := g.classAccess().Read(c.Request.Context(), c.Param("name"))
	if answerRefusal(c, refused) {
		return
	}
	c.JSON(http.StatusOK, access)
}

// handleSetNodeClassAccess answers PUT /api/v1/station/node-classes/{name}/access: the password of the class's computers
// and, where sudo asks for another, that one.
func (g *Gateway) handleSetNodeClassAccess(c *gin.Context) {
	var request classaccess.Request
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	access, refused := g.classAccess().Enter(c.Request.Context(), c.Param("name"), request, actorOf(c))
	if answerRefusal(c, refused) {
		return
	}
	c.JSON(http.StatusOK, access)
}
