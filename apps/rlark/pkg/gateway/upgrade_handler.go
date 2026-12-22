package gateway

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// prepareUpgradeJobForCreate sets GenerateName and validates the image before
// the generic create handler persists the object. When it returns false it has
// answered the request.
func (g *Gateway) prepareUpgradeJobForCreate(c *gin.Context, body []byte) ([]byte, bool) {
	var job rlarkv1alpha1.UpgradeJob
	if err := json.Unmarshal(body, &job); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return nil, false
	}

	if job.Spec.Image == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "spec.image is required")
		return nil, false
	}

	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(c.Request.Context(), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "could not verify upgrade target clusters: "+err.Error(), err)
		return nil, false
	}
	if err := clusterupgrade.Preflight(job.Spec, clusters.Items); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return nil, false
	}

	job.GenerateName = "up-"
	if job.Annotations == nil {
		job.Annotations = map[string]string{}
	}

	prepared, _ := json.Marshal(&job) // a decoded UpgradeJob always encodes
	return prepared, true
}
