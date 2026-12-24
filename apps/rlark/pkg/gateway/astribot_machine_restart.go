package gateway

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// The node's tuner takes a restart asked for by the label and records how it went in the annotation.
const (
	restartRequestLabel    = "rlark.io/restart-request"
	restartStateAnnotation = "rlark.io/restart-request-state"
)

// handleMachineRestart records a single tuner request against the physical Node
// confirmed by the administrator. A successful submission does not mean it rebooted.
func (g *Gateway) handleMachineRestart(c *gin.Context) {
	var input struct {
		ID      string `json:"request_id"`
		UID     string `json:"node_uid"`
		Version string `json:"resource_version"`
	}
	name, ns := c.Param("name"), c.Query("namespace")
	if readOneJSON(c, 4096, &input) != nil ||
		len(validation.IsDNS1123Subdomain(name)) != 0 || len(validation.IsDNS1123Label(ns)) != 0 ||
		len(validation.IsDNS1123Label(input.ID)) != 0 || input.UID == "" || input.Version == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "namespace, node, request_id, node_uid and resource_version are required")
		return
	}
	if !g.authorizeTenantObjectByName(c, "nodes", ns, name) {
		return
	}
	ctx := c.Request.Context()
	nodes := g.accessors["nodes"]
	result, err := nodes.get(ctx, ns, name, metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	node := result.(*rlarkv1alpha1.Node)
	if err := g.validateRollCallRobot(ctx, node, input.UID); err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	previous := node.Labels[restartRequestLabel]
	if previous == input.ID {
		c.Status(http.StatusAccepted)
		return
	}
	isS1U := strings.EqualFold(node.Labels[stationv1alpha1.RobotModelLabel], "s1u")
	heldByVendor := node.Labels[stations.RobotHolderLabel] == stations.RobotHeldVendor
	if node.ResourceVersion != input.Version || !isS1U || heldByVendor {
		respondError(c, http.StatusConflict, CodeResourceConflict, "node changed, is not an S1U, or is held by its vendor")
		return
	}
	if previous != "" && !restartEnded(node, previous) {
		respondError(c, http.StatusConflict, CodeResourceConflict, "a machine restart is still outstanding")
		return
	}
	if err := g.validateRollCallMember(ctx, ns, name, input.UID); err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	patch, _ := json.Marshal(gin.H{"metadata": gin.H{
		"resourceVersion": input.Version, "labels": map[string]string{restartRequestLabel: input.ID},
	}})
	if _, err := nodes.patch(ctx, ns, name, patch); err != nil {
		respondCreateError(c, err)
		return
	}
	c.Status(http.StatusAccepted)
}

func restartEnded(node *rlarkv1alpha1.Node, request string) bool {
	var record struct{ Profile, Done, Failed string }
	_ = json.Unmarshal([]byte(node.Annotations[restartStateAnnotation]), &record)
	return record.Profile == request && (record.Done != "" || record.Failed != "")
}
