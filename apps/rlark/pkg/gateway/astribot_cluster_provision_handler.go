package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/workflow"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// handleListClusterProvisions answers GET /api/v1/cluster-provisions.
func (g *Gateway) handleListClusterProvisions(c *gin.Context) {
	list, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().List(c.Request.Context(), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "list cluster provisions: "+err.Error(), err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": list.Items})
}

// provisionOf reads the ClusterProvision the request names. On failure it has answered.
func (g *Gateway) provisionOf(c *gin.Context) (*rlarkv1alpha1.ClusterProvision, bool) {
	return objectNamed(c, "cluster provision", g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get)
}

// handleGetClusterProvision answers GET /api/v1/cluster-provisions/:name.
func (g *Gateway) handleGetClusterProvision(c *gin.Context) {
	if p, found := g.provisionOf(c); found {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": p})
	}
}

// handleCreateClusterProvision answers POST /api/v1/cluster-provisions.
func (g *Gateway) handleCreateClusterProvision(c *gin.Context) {
	var request workflow.CreateClusterProvisionRequest
	if !bindJSON(c, &request) {
		return
	}
	p, err := g.provisioningWorkflow.CreateClusterProvision(c.Request.Context(), request, actorOf(c))
	respondDone(c, http.StatusCreated, gin.H{"success": true, "data": p}, err)
}

// handleRetryClusterProvision answers POST /api/v1/cluster-provisions/:name/retry.
func (g *Gateway) handleRetryClusterProvision(c *gin.Context) {
	var request workflow.ClusterProvisionRequest
	if !bindJSON(c, &request) {
		return
	}
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	p, err := g.provisioningWorkflow.RetryClusterProvision(c.Request.Context(), p, request)
	respondDone(c, http.StatusAccepted, gin.H{"success": true, "data": p}, err)
}

// handleClusterProvisionCode answers POST /api/v1/cluster-provisions/:name/code: a code for the machine that becomes
// the new cluster's control plane. It is answered once, with the line to run on the machine.
func (g *Gateway) handleClusterProvisionCode(c *gin.Context) {
	var request nodeadmission.ReissueRequest
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, true) {
		return
	}
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	issued, err := g.provisioningWorkflow.IssueProvisionCode(c.Request.Context(), p, actorOf(c), request.TTLSeconds)
	if err != nil {
		respondFailure(c, err.Error(), err)
		return
	}
	respondIssued(c, issued)
}

// handleClearClusterProvision answers POST /api/v1/cluster-provisions/:name/clear with what was done, a line a step.
func (g *Gateway) handleClearClusterProvision(c *gin.Context) {
	var request workflow.ClusterProvisionRequest
	if !bindJSON(c, &request) {
		return
	}
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	cleared, err := g.provisioningWorkflow.ClearClusterProvision(c.Request.Context(), p, request)
	respondCleared(c, cleared, err)
}

// respondCleared answers what the clear of a making or a join did, a line a step, also when it stopped on the way.
func respondCleared(c *gin.Context, cleared workflow.Cleared, err error) {
	switch {
	case err != nil:
		respondFailure(c, err.Error(), err)
	case cleared.Stopped != nil:
		status := http.StatusBadGateway
		if apierrors.IsConflict(cleared.Stopped) {
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"success": false, "message": cleared.Stopped.Error(), "steps": cleared.Steps})
	default:
		c.JSON(http.StatusOK, gin.H{"success": true, "steps": cleared.Steps})
	}
}
