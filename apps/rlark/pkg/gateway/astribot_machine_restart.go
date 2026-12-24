package gateway

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// The node's tuner takes a restart asked for by the label and records how it went in the annotation.
const (
	restartRequestLabel    = "rlark.io/restart-request"
	restartStateAnnotation = "rlark.io/restart-request-state"
)

type machineRestartRequest struct {
	ID      string `json:"request_id"`
	UID     string `json:"node_uid"`
	Version string `json:"resource_version"`
}

func (r machineRestartRequest) valid(namespace, name string) bool {
	validNode := len(validation.IsDNS1123Subdomain(name)) == 0 && len(validation.IsDNS1123Label(namespace)) == 0
	return validNode && len(validation.IsDNS1123Label(r.ID)) == 0 && r.UID != "" && r.Version != ""
}

// handleMachineRestart records a single tuner request against the physical Node
// confirmed by the administrator. A successful submission does not mean it rebooted.
func (g *Gateway) handleMachineRestart(c *gin.Context) {
	var request machineRestartRequest
	name, namespace := c.Param("name"), c.Query("namespace")
	if httpjson.Decode(c.Writer, c.Request, 4096, &request) != nil || !request.valid(namespace, name) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "namespace, node, request_id, node_uid and resource_version are required")
		return
	}
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return
	}
	ctx, nodes := c.Request.Context(), g.accessors["nodes"]
	result, err := nodes.get(ctx, namespace, name, metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	node := result.(*rlarkv1alpha1.Node)
	if err := g.validateRollCallRobot(ctx, node, request.UID); err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	if node.Labels[restartRequestLabel] == request.ID {
		c.Status(http.StatusAccepted)
		return
	}
	if refused := restartRefusal(node, request.Version); refused != nil {
		respondRefusal(c, refused)
		return
	}
	if err := g.validateRollCallMember(ctx, namespace, name, request.UID); err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	patch, _ := json.Marshal(gin.H{"metadata": gin.H{
		"resourceVersion": request.Version, "labels": map[string]string{restartRequestLabel: request.ID},
	}})
	if _, err := nodes.patch(ctx, namespace, name, patch); err != nil {
		respondCreateError(c, err)
		return
	}
	c.Status(http.StatusAccepted)
}

// restartRefusal is why the node, confirmed at this version, takes no new restart; nil when it does.
func restartRefusal(node *rlarkv1alpha1.Node, version string) *refusal {
	isS1U := strings.EqualFold(node.Labels[stationv1alpha1.RobotModelLabel], "s1u")
	heldByVendor := node.Labels[stations.RobotHolderLabel] == stations.RobotHeldVendor
	if node.ResourceVersion != version || !isS1U || heldByVendor {
		return refuseConflict("node changed, is not an S1U, or is held by its vendor")
	}
	if previous := node.Labels[restartRequestLabel]; previous != "" && !restartEnded(node, previous) {
		return refuseConflict("a machine restart is still outstanding")
	}
	return nil
}

func restartEnded(node *rlarkv1alpha1.Node, request string) bool {
	var record struct{ Profile, Done, Failed string }
	_ = json.Unmarshal([]byte(node.Annotations[restartStateAnnotation]), &record)
	return record.Profile == request && (record.Done != "" || record.Failed != "")
}
