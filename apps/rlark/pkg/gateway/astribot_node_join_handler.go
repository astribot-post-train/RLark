package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/workflow"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

// handleListNodeJoins answers GET /api/v1/station/node-joins?cluster_id=: the cluster's joins, running ones first,
// then the newest.
func (g *Gateway) handleListNodeJoins(c *gin.Context) {
	clusterID := c.Query("cluster_id")
	if clusterID == "" {
		respondRefusal(c, refuse.Invalid("cluster_id is required"))
		return
	}
	items, err := workflow.NodeJoinsOf(c.Request.Context(), g.kubeClient, clusterID)
	if err != nil {
		respondKubeError(c, "list node joins: "+err.Error(), err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// nodeJoinOf reads the NodeJoin the request names. On failure it has answered.
func (g *Gateway) nodeJoinOf(c *gin.Context) (*rlarkv1alpha1.NodeJoin, bool) {
	return objectNamed(c, "node join", g.kubeClient.RlinfV1alpha1().NodeJoins().Get)
}

// handleGetNodeJoin answers GET /api/v1/station/node-joins/:name.
func (g *Gateway) handleGetNodeJoin(c *gin.Context) {
	if j, found := g.nodeJoinOf(c); found {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"data": j})
	}
}

// handleCreateNodeJoin answers POST /api/v1/station/node-joins.
func (g *Gateway) handleCreateNodeJoin(c *gin.Context) {
	var request workflow.CreateNodeJoinRequest
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	if answerRefusal(c, request.Validate()) {
		return
	}
	namespace, err := g.stationNamespace(c, request.ClusterID)
	if err != nil {
		return
	}
	j, err := g.provisioningWorkflow.CreateNodeJoin(c.Request.Context(), request, actorOf(c), namespace)
	if err != nil {
		respondFailure(c, err.Error(), err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{"data": j})
}

// joinToChange reads what is asked of the NodeJoin the request names, the join and its cluster's agent namespace. On
// failure it has answered.
func (g *Gateway) joinToChange(c *gin.Context, emptyAllowed bool) (
	request workflow.NodeJoinRequest, j *rlarkv1alpha1.NodeJoin, namespace string, ok bool,
) {
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, emptyAllowed) {
		return request, nil, "", false
	}
	if j, ok = g.nodeJoinOf(c); !ok {
		return request, nil, "", false
	}
	namespace, err := g.stationNamespace(c, j.Spec.ClusterID)
	return request, j, namespace, err == nil
}

// handleRetryNodeJoin answers POST /api/v1/station/node-joins/:name/retry.
func (g *Gateway) handleRetryNodeJoin(c *gin.Context) {
	request, j, namespace, ok := g.joinToChange(c, false)
	if !ok {
		return
	}
	j, err := g.provisioningWorkflow.RetryNodeJoin(c.Request.Context(), j, namespace, request)
	respondDone(c, http.StatusAccepted, gin.H{"data": j}, err)
}

// handleClearNodeJoin answers POST /api/v1/station/node-joins/:name/clear with what was done, a line a step.
func (g *Gateway) handleClearNodeJoin(c *gin.Context) {
	request, j, namespace, ok := g.joinToChange(c, true)
	if !ok {
		return
	}
	cleared, err := g.provisioningWorkflow.ClearNodeJoin(c.Request.Context(), j, namespace, actorOf(c), request)
	respondCleared(c, cleared, err)
}
