package gateway

import (
	"net/http"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/rlinf/rlark/apps/rlark/astribot/machinerequest"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

const maxNodeOperationRequestBytes = 64 << 10

func (g *Gateway) handleCreateNodeOperation(c *gin.Context) {
	var request machinerequest.RemovalRequest
	if !decodeOneJSON(c, maxNodeOperationRequestBytes, &request, false) {
		return
	}
	operation, created, refused := g.machineRequests().Remove(c.Request.Context(), request, c.GetString(authSubjectKey))
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	if created {
		c.Header("Location", nodeOperationPath(operation.GetName(), request.ClusterID))
	}
	c.JSON(http.StatusAccepted, safeNodeOperation(operation))
}

func nodeOperationPath(name, clusterID string) string {
	return "/api/v1/station/node-operations/" + name + "?cluster_id=" + clusterID
}

func safeNodeOperation(op *unstructured.Unstructured) map[string]any {
	metadata := map[string]any{"name": op.GetName(), "namespace": op.GetNamespace()}
	// A rejoin is answered before station-controller has made its operation.
	if op.GetUID() != "" {
		metadata["uid"], metadata["creationTimestamp"] = op.GetUID(), op.GetCreationTimestamp()
	}
	// What a removal's PowerOff stage found (station-controller, RobotPowerOff).
	if note := op.GetAnnotations()[stationv1alpha1.PowerOffAnnotation]; note != "" {
		metadata["annotations"] = map[string]string{stationv1alpha1.PowerOffAnnotation: note}
	}
	return map[string]any{
		"apiVersion": op.GetAPIVersion(), "kind": op.GetKind(), "metadata": metadata,
		"spec": op.Object["spec"], "status": op.Object["status"],
	}
}

func (g *Gateway) handleGetNodeOperation(c *gin.Context) {
	_, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	op, err := g.nodeOperations(namespace).Get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if refused := refuse.Lookup(err, "node operation not found", "node operation lookup failed"); refused != nil {
		respondRefusal(c, refused)
		return
	}
	c.JSON(http.StatusOK, safeNodeOperation(op))
}

func (g *Gateway) handleListNodeOperations(c *gin.Context) {
	_, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	options, ok := pageOptions(c, 100)
	if !ok {
		return
	}
	items, err := g.nodeOperations(namespace).List(c.Request.Context(), options)
	if err != nil {
		respondUnavailable(c, "node operations lookup failed")
		return
	}
	out := make([]map[string]any, 0, len(items.Items))
	for i := range items.Items {
		out = append(out, safeNodeOperation(&items.Items[i]))
	}
	c.JSON(http.StatusOK, gin.H{"items": out, "continue": items.GetContinue()})
}
