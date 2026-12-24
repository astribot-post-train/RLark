package gateway

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/workflow"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// respondJoinFailure answers a refusal in the envelope of the node joins, whose reason the console reads, and any other
// error as the management API's.
func respondJoinFailure(c *gin.Context, err error) {
	refused, ok := errors.AsType[*refuse.Refusal](err)
	if !ok {
		respondKubeError(c, err.Error(), err)
		return
	}
	body := gin.H{"error": refused.Message}
	if refused.AnswerReason != "" {
		body["reason"] = refused.AnswerReason
	}
	c.JSON(refused.Status, body)
}

// handleListNodeJoins answers GET /api/v1/station/node-joins?cluster_id=: the cluster's joins, running ones first,
// then the newest.
func (g *Gateway) handleListNodeJoins(c *gin.Context) {
	clusterID := c.Query("cluster_id")
	if clusterID == "" {
		respondJoinFailure(c, refuse.Invalid("cluster_id is required"))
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
	j, err := g.kubeClient.RlinfV1alpha1().NodeJoins().Get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, "get node join: "+err.Error(), err)
	}
	return j, err == nil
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
	if refused := request.Validate(); refused != nil {
		respondJoinFailure(c, refused)
		return
	}
	namespace, err := g.stationNamespace(c, request.ClusterID)
	if err != nil {
		return
	}
	j, err := g.provisioningWorkflow.CreateNodeJoin(c.Request.Context(), request, actorOf(c), namespace)
	if err != nil {
		respondJoinFailure(c, err)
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
	if err != nil {
		respondJoinFailure(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"data": j})
}

// handleClearNodeJoin answers POST /api/v1/station/node-joins/:name/clear with what was done, a line a step.
func (g *Gateway) handleClearNodeJoin(c *gin.Context) {
	request, j, namespace, ok := g.joinToChange(c, true)
	if !ok {
		return
	}
	cleared, err := g.provisioningWorkflow.ClearNodeJoin(c.Request.Context(), j, namespace, actorOf(c), request)
	switch {
	case err != nil:
		respondJoinFailure(c, err)
	case cleared.Stopped != nil:
		c.JSON(clearStoppedStatus(cleared.Stopped), gin.H{"error": cleared.Stopped.Error(), "steps": cleared.Steps})
	default:
		c.JSON(http.StatusOK, gin.H{"steps": cleared.Steps})
	}
}
