package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/machinerequest"
)

// handleSetRobotHolder answers PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-holder:
// who is to hold a robot, its vendor's software or RLark. It is written on the
// robot's Machine, where station-controller acts on it: a takeover waits for
// the vendor's software to let go and joins the robot as a full node, a return
// takes the node out of its cluster and leaves its components stopped on the
// robot. Neither touches the robot's motors or restarts it: it is wanted as it
// is found. A return with offline is for a robot that does not answer: it
// leaves its cluster and is its vendor's at once, and what a return does on the
// robot is done by itself once it answers again. The call is in the audit log.
func (g *Gateway) handleSetRobotHolder(c *gin.Context) {
	var request machinerequest.HolderRequest
	if c.ShouldBindJSON(&request) != nil {
		request.Holder = "" // what could not be read whole names no holder
	}
	if refused := request.Validate(); refused != nil {
		respondRefusal(c, refused)
		return
	}
	name, namespace := c.Param("name"), c.Query("namespace")
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return
	}
	asked, refused := g.machineRequests().SetHolder(c.Request.Context(), name, namespace, request, c.GetString(authSubjectKey))
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	status := http.StatusOK
	if asked {
		status = http.StatusAccepted
	}
	c.JSON(status, gin.H{"holder": request.Holder})
}
