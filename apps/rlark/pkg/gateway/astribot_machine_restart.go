package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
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
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(json.RawMessage)) != io.EOF ||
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
	const label = "rlark.io/restart-request"
	previous := node.Labels[label]
	if previous == input.ID {
		c.Status(http.StatusAccepted)
		return
	}
	if node.ResourceVersion != input.Version || !strings.EqualFold(node.Labels["rlark.io/robot-model"], "s1u") ||
		node.Labels["rlark.io/robot-holder"] == "vendor" || node.Labels["rlark.io/robot-claim"] != "" {
		respondError(c, http.StatusConflict, CodeResourceConflict, "node changed, is not an S1U, or is in use")
		return
	}
	if previous != "" {
		var record struct{ Profile, Done string }
		var maintenance struct{ Of, State string }
		_ = json.Unmarshal([]byte(node.Annotations["rlark.io/restart-request-state"]), &record)
		_ = json.Unmarshal([]byte(node.Annotations["rlark.io/maintenance"]), &maintenance)
		done := record.Profile == previous && record.Done != ""
		failed := maintenance.Of == "request "+previous && maintenance.State == "failed"
		refused := record.Profile != previous && maintenance.Of != "request "+previous &&
			strings.Contains(node.Annotations["rlark.io/node-profile-report"], "restart request "+previous+" refused")
		if !done && !failed && !refused {
			respondError(c, http.StatusConflict, CodeResourceConflict, "a machine restart is still outstanding")
			return
		}
	}
	if err := g.validateRollCallMember(ctx, ns, name, input.UID); err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	patch, _ := json.Marshal(gin.H{"metadata": gin.H{"resourceVersion": input.Version, "labels": map[string]string{label: input.ID}}})
	if _, err := nodes.patch(ctx, ns, name, patch); err != nil {
		respondCreateError(c, err)
		return
	}
	c.Status(http.StatusAccepted)
}
