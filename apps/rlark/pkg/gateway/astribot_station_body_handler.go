package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// handleStationBodyState answers GET /api/v1/station/stations/:name/body-state?cluster_id=&node_uid=: what the robot's
// body observer says of its joints and endpoints now, and what its model lets the console show.
func (g *Gateway) handleStationBodyState(c *gin.Context) {
	name, uid := c.Param("name"), c.Query("node_uid")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	agentID, err := g.observedStation(ctx, c.Query("cluster_id"), name, uid)
	if err != nil {
		respondNotObserved(c, "Could not verify cluster ownership", err)
		return
	}
	member := stations.MemberReader(g.readStationMember)
	node, err := member.StationNode(ctx, agentID, name, uid)
	if err != nil {
		respondNotObserved(c, "Member node is unavailable", err)
		return
	}
	model, body := node.Labels[stationv1alpha1.RobotModelLabel], node.Labels[stationv1alpha1.RobotBodyLabel]
	c.Header("Cache-Control", "no-store")
	if !stations.ObservesBody(model, body) {
		c.JSON(http.StatusOK, gin.H{"state": "unsupported"})
		return
	}
	snapshot, refused := member.BodySnapshot(ctx, agentID, name, uid, body)
	if answerRefusal(c, refused) {
		return
	}
	answer := gin.H{"state": "unavailable", "body": body, "capabilities": stations.BodyCapabilities(model)}
	if snapshot != nil {
		answer["state"], answer["snapshot"] = "available", snapshot
	}
	c.JSON(http.StatusOK, answer)
}

// respondNotObserved answers why a station was not read: a refusal as it says, another error, which it logs, with the
// message alone.
func respondNotObserved(c *gin.Context, message string, err error) {
	if refused, ok := errors.AsType[*refuse.Refusal](err); ok {
		respondRefusal(c, refused)
		return
	}
	log.FromContext(c.Request.Context()).Error(err, message, "cluster", c.Query("cluster_id"), "node", c.Param("name"))
	respondUnavailable(c, message)
}
