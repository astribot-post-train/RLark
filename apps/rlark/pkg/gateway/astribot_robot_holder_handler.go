package gateway

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// handleSetRobotHolder answers PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-holder:
// who is to hold a robot, its vendor's software or RLark. It is written on the
// robot's Machine, where station-controller acts on it: a takeover waits for
// the vendor's software to let go and joins the robot as a full node, a return
// takes the node out of its cluster and leaves its components stopped on the
// robot. Neither touches the robot's motors or restarts it: it is wanted as it
// is found. A return with offline is for a robot that does not answer: it
// leaves its cluster and is its vendor's at once, and what a return does on the
// robot is done by itself once it answers again. The call is in the audit log.
func (g *Gateway) handleSetRobotHolder(c *gin.Context) {
	var request struct {
		Holder  string `json:"holder"`
		Offline bool   `json:"offline"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Holder != stations.RobotHeldVendor && request.Holder != stations.RobotHeldRLark {
		c.JSON(http.StatusBadRequest, gin.H{"error": "holder must be vendor or rlark"})
		return
	}
	if request.Offline && request.Holder != stations.RobotHeldVendor {
		c.JSON(http.StatusBadRequest, gin.H{"error": "only a return is offline"})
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
	// The Machine as first read: a retry goes ahead only while nobody else asked for it meanwhile.
	asked := machine.DeepCopy()
	for retried := false; ; retried = true {
		joins, err := g.machineJoins(ctx)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "NodeOperation request failed"})
			return
		}
		view := stations.MachineView(machine, joins, nil)
		holder, _, _ := unstructured.NestedString(machine.Object, "spec", "admit", "holder")
		// A robot whose Machine still names a join that stopped (s1u-135 12-03: its first join Blocked, a later one
		// joined it) reads Admitted with a problem: it is held as its NodeAdmission says all the same.
		if holder == "" && view.Phase != "Discovered" {
			// A robot that joined before it could change hands has no holder on its Machine: it is held as its
			// NodeAdmission says (RLark's, joined as a full node), as station-controller reads it too.
			admission, err := g.stationClient.Resource(nodeAdmissionGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil && !apierrors.IsNotFound(err) {
				c.JSON(http.StatusBadGateway, gin.H{"error": "NodeAdmission request failed"})
				return
			}
			if err == nil {
				holder, _, _ = unstructured.NestedString(admission.Object, "spec", "labels", stations.RobotHolderLabel)
			}
		}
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
		// A robot that joined before it could change hands has no admission on its Machine at all: the cluster it is to
		// change hands in is the one it joined (12-03: the return of 313, 314 and 347 was refused for the missing field).
		cluster, _, _ := unstructured.NestedString(machine.Object, "spec", "admit", "clusterID")
		if cluster == "" {
			cluster, _, _ = unstructured.NestedString(machine.Object, "status", "clusterID")
		}
		for field, value := range map[string]string{"clusterID": cluster, "holder": request.Holder, "requestedBy": actor, "requestedAt": now.Format(time.RFC3339)} {
			_ = unstructured.SetNestedField(machine.Object, value, "spec", "admit", field)
		}
		_ = unstructured.SetNestedField(machine.Object, request.Offline, "spec", "admit", "offline")
		_, err = machines.Update(ctx, machine, metav1.UpdateOptions{})
		// Discovery sightings and the Machine's reconciler write its status all the time, which moves its
		// resourceVersion without touching who asked for what: read it once more and ask again. A spec that
		// changed meanwhile is another asker's, and stays a conflict.
		if apierrors.IsConflict(err) && !retried {
			if latest, getErr := machines.Get(ctx, asked.GetName(), metav1.GetOptions{}); getErr == nil && apiequality.Semantic.DeepEqual(latest.Object["spec"], asked.Object["spec"]) {
				machine = latest
				continue
			}
		}
		log.FromContext(ctx).WithName("audit").Info("robot holder", "action", "set", "actor", actor, "namespace", namespace, "node", name, "was", holder, "now", request.Holder, "offline", request.Offline, "set", err == nil)
		switch {
		case apierrors.IsConflict(err):
			c.JSON(http.StatusConflict, gin.H{"error": "the robot changed meanwhile; try again"})
		case err != nil:
			c.JSON(http.StatusBadGateway, gin.H{"error": "Machine request failed"})
		default:
			c.JSON(http.StatusAccepted, gin.H{"holder": request.Holder})
		}
		return
	}
}
