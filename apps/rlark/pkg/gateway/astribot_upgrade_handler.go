package gateway

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/batchplan"
)

// upgradeTargetsAllowed refuses an UpgradeJob none of whose target clusters can be upgraded the way it asks. body is
// what prepareUpgradeJobForCreate encoded. When it returns false it has answered the request.
func (g *Gateway) upgradeTargetsAllowed(c *gin.Context, body []byte) bool {
	var job rlarkv1alpha1.UpgradeJob
	_ = json.Unmarshal(body, &job)
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(c.Request.Context(), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "could not verify upgrade target clusters: "+err.Error(), err)
		return false
	}
	if err := batchplan.Preflight(job.Spec, clusters.Items); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return false
	}
	return true
}
