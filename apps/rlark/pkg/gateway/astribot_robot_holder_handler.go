package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// handleSetRobotHolder answers PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-holder:
// who is to hold a robot, its vendor's software or RLark. It is written on the
// robot's Machine, where station-controller acts on it: a takeover waits for
// the vendor's software to let go and joins the robot as a full node, a return
// powers it off, takes the node out of its cluster, takes back what RLark
// placed on the robot and restarts it. A robot taken over stays powered off
// until it is told otherwise. The call is in the audit log.
func (g *Gateway) handleSetRobotHolder(c *gin.Context) {
	var request struct {
		Holder string `json:"holder"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Holder != stations.RobotHeldVendor && request.Holder != stations.RobotHeldRLark {
		c.JSON(http.StatusBadRequest, gin.H{"error": "holder must be vendor or rlark"})
		return
	}
	ctx, name, namespace, actor := c.Request.Context(), c.Param("name"), c.Query("namespace"), c.GetString(authSubjectKey)
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return
	}
	machines := g.stationClient.Resource(machineGVR).Namespace(machineNamespace)
	list, err := machines.List(ctx, metav1.ListOptions{})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "Machine request failed"})
		return
	}
	var machine *unstructured.Unstructured
	for i := range list.Items {
		node, _, _ := unstructured.NestedString(list.Items[i].Object, "status", "nodeName")
		cluster, _, _ := unstructured.NestedString(list.Items[i].Object, "status", "clusterID")
		if node == name && cluster != "" {
			if agent, err := g.stationNamespace(c, cluster); err != nil {
				return
			} else if agent == namespace {
				machine = &list.Items[i]
				break
			}
		}
	}
	if machine == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no robot joined from the list of machines is this node"})
		return
	}
	joins, err := g.machineJoins(ctx)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "NodeOperation request failed"})
		return
	}
	view := stations.MachineView(machine, joins, nil)
	holder, _, _ := unstructured.NestedString(machine.Object, "spec", "admit", "holder")
	nodes := g.stationClient.Resource(siteNodeGVR).Namespace(namespace)
	node, err := nodes.Get(ctx, name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		c.JSON(http.StatusBadGateway, gin.H{"error": "Node request failed"})
		return
	}
	switch {
	case view.Phase == "Admitted" && view.Problem == "":
		c.JSON(http.StatusConflict, gin.H{"error": "the robot is changing hands already"})
		return
	case holder == "" || view.Phase == "Discovered":
		c.JSON(http.StatusConflict, gin.H{"error": "the robot did not join held by its vendor or by RLark"})
		return
	case holder == request.Holder && view.Problem == "":
		c.JSON(http.StatusOK, gin.H{"holder": holder})
		return
	case request.Holder == stations.RobotHeldVendor && node != nil && node.GetLabels()[stations.RobotClaimLabel] != "":
		c.JSON(http.StatusConflict, gin.H{"error": "Run " + node.GetLabels()[stations.RobotClaimLabel] + " holds the robot: end it first"})
		return
	}
	now := time.Now().UTC()
	if request.Holder == stations.RobotHeldRLark && node != nil {
		// Taking it over powers nothing on.
		record, _ := json.Marshal(map[string]string{"desired": "off", "by": "takeover (" + actor + ")", "at": now.Format(time.RFC3339)})
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
			"labels":      map[string]string{stations.RobotPowerLabel: fmt.Sprintf("off.%d", now.Unix())},
			"annotations": map[string]string{stations.RobotPowerSetAnnotation: string(record)},
		}})
		if _, err := nodes.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "Node request failed"})
			return
		}
	}
	for field, value := range map[string]string{"holder": request.Holder, "requestedBy": actor, "requestedAt": now.Format(time.RFC3339)} {
		_ = unstructured.SetNestedField(machine.Object, value, "spec", "admit", field)
	}
	_, err = machines.Update(ctx, machine, metav1.UpdateOptions{})
	log.FromContext(ctx).WithName("audit").Info("robot holder", "action", "set", "actor", actor, "namespace", namespace, "node", name, "was", holder, "now", request.Holder, "set", err == nil)
	switch {
	case apierrors.IsConflict(err):
		c.JSON(http.StatusConflict, gin.H{"error": "the robot changed meanwhile; try again"})
	case err != nil:
		c.JSON(http.StatusBadGateway, gin.H{"error": "Machine request failed"})
	default:
		c.JSON(http.StatusAccepted, gin.H{"holder": request.Holder})
	}
}
