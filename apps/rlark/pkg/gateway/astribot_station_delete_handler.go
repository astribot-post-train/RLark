package gateway

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/types"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// handleDeleteStation answers DELETE /api/v1/station/stations/:name?cluster_id=: the record of a site node that is not in
// its cluster (stations.DeleteEnrollment). One that changed meanwhile answers 409; one that is gone already is deleted:
// the request can be made again.
func (g *Gateway) handleDeleteStation(c *gin.Context) {
	clusterID, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	ctx, name := c.Request.Context(), c.Param("name")
	found, refused := stations.DeleteEnrollment(ctx, g.enrollments(namespace), g.rlarkNodes(namespace), name)
	if answerRefusal(c, refused) {
		return
	}
	if found {
		log.FromContext(ctx).WithName("audit").Info("site node", "action", "delete",
			"actor", actorOf(c), "cluster", clusterID, "node", name)
	}
	c.Status(http.StatusOK)
}

// handleForgetConflictingStation clears only the selected enrollment instance.
func (g *Gateway) handleForgetConflictingStation(c *gin.Context) {
	clusterID, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	uid := c.Query("record_uid")
	if uid == "" || len(uid) > 128 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "record_uid is required")
		return
	}
	ctx, name := c.Request.Context(), c.Param("name")
	resource := g.enrollments(namespace)
	err := stations.ForgetConflictingEnrollment(ctx, resource, name, types.UID(uid))
	switch {
	case errors.Is(err, stations.ErrEnrollmentChanged):
		respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
	case err != nil:
		respondUnavailable(c, refuse.StationRequestFailed)
	default:
		log.FromContext(ctx).WithName("audit").Info("site node", "action", "forget-conflict",
			"actor", actorOf(c), "cluster", clusterID, "node", name, "recordUID", uid)
		c.Status(http.StatusOK)
	}
}
