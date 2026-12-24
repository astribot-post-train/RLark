package stations

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
)

// A robot's cameras are served by its model Addon (s1u-robot's video container, astribot/s1u/device/cameras.py) on
// the node's address, read-only; the Gateway reaches them through the member cluster's API server, as a proxy of that
// Pod, and decides who may look.
const (
	RobotAddonNamespace = "rlark-system"
	RobotAddonSelector  = "app.kubernetes.io/name=s1u-robot"
	RobotCameraPort     = "18891"

	robotAddonPods = "/api/v1/namespaces/" + RobotAddonNamespace + "/pods"
)

// RunningRobotAddon looks up the authorized node and the standing robot Addon Pod on it.
func (r CameraRoutes) RunningRobotAddon(c *gin.Context) (agent, pod string, ok bool) {
	if agent, ok = r.robotCluster(c); !ok {
		return "", "", false
	}
	pod, refused := r.robotAddonPod(c.Request.Context(), agent, c.Param("name"))
	if refused != nil {
		r.RespondError(c, refused.status, refused.kind, refused.message)
	}
	return agent, pod, refused == nil
}

// robotCluster authorizes the node and names its cluster; it asks nothing of that cluster.
func (r CameraRoutes) robotCluster(c *gin.Context) (string, bool) {
	namespace := c.Query("namespace")
	if !r.AuthorizeNode(c, namespace, c.Param("name")) {
		return "", false
	}
	agent, ok := strings.CutPrefix(namespace, apis.RLarkAgentNamespacePrefix)
	if !ok {
		r.RespondError(c, http.StatusBadRequest, InvalidRequest, "namespace is the robot's cluster ("+apis.RLarkAgentNamespacePrefix+"<cluster>)")
	}
	return agent, ok
}

// robotAddonPod is the s1u-robot Pod that runs on the node.
func (r CameraRoutes) robotAddonPod(ctx context.Context, agent, node string) (string, *refusal) {
	query := url.Values{"labelSelector": {RobotAddonSelector}, "fieldSelector": {"spec.nodeName=" + node}}
	var pods corev1.PodList
	status, err := r.ReadMember.readObject(ctx, agent, robotAddonPods+"?"+query.Encode(), noReadLimit, &pods)
	if status == 0 {
		return "", badGateway("the cluster's Pods: %v", err)
	}
	if err != nil {
		return "", badGateway("the cluster's Pods: HTTP %d", status)
	}
	running := slices.IndexFunc(pods.Items, func(pod corev1.Pod) bool {
		return pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodRunning
	})
	if running < 0 {
		return "", &refusal{http.StatusNotFound, NotFound, "no s1u-robot Pod runs on " + node}
	}
	return pods.Items[running].Name, nil
}

// stationLogs reads the bounded tail of the standing Station container.
func (r CameraRoutes) stationLogs(c *gin.Context) {
	agent, pod, ok := r.RunningRobotAddon(c)
	if !ok {
		return
	}
	logs, refused := r.readStationLogs(c.Request.Context(), agent, pod)
	if refused != nil {
		r.RespondError(c, refused.status, refused.kind, refused.message)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"logs": logs})
}

func (r CameraRoutes) readStationLogs(ctx context.Context, agent, pod string) (string, *refusal) {
	answer, err := r.ReadMember(ctx, agent, robotAddonPods+"/"+pod+"/log?container=station&tailLines=200&limitBytes=131072")
	if err != nil {
		return "", badGateway("Station logs: %v", err)
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusOK {
		return "", badGateway("Station logs: HTTP %d", answer.StatusCode)
	}
	logs, err := io.ReadAll(io.LimitReader(answer.Body, 131072))
	if err != nil {
		return "", badGateway("Station logs: %v", err)
	}
	return string(logs), nil
}
