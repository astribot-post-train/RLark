package stations

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"

	"github.com/gin-gonic/gin"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A robot's cameras are served by its model Addon (s1u-robot's video container, astribot/s1u/device/cameras.py) on
// the node's address, read-only; the Gateway reaches them through the member cluster's API server, as a proxy of that
// Pod, and decides who may look.
const (
	RobotAddonNamespace = "rlark-system"
	RobotAddonSelector  = "app.kubernetes.io/name=s1u-robot"

	robotAddonPods = "/api/v1/namespaces/" + RobotAddonNamespace + "/pods"
)

// RobotAddonPodsOn is the API server's path that lists the robot Addon's Pods on a node.
func RobotAddonPodsOn(node string) string {
	query := url.Values{"labelSelector": {RobotAddonSelector}, "fieldSelector": {"spec.nodeName=" + node}}
	return robotAddonPods + "?" + query.Encode()
}

// RobotCameraAddress is the API server's path to what the camera service of a robot Addon Pod answers at path.
func RobotCameraAddress(pod, path string) string {
	return robotAddonPods + "/" + pod + ":18891/proxy" + path
}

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

// robotAddonPod is the s1u-robot Pod that runs on the node.
func (r CameraRoutes) robotAddonPod(ctx context.Context, agent, node string) (string, *refusal) {
	var pods corev1.PodList
	status, err := r.ReadMember.readObject(ctx, agent, RobotAddonPodsOn(node), noReadLimit, &pods)
	if status == 0 {
		return "", badGateway("the cluster's Pods: %v", err)
	}
	if err != nil {
		return "", badGateway("the cluster's Pods: HTTP %d", status)
	}
	running := RunningPods(pods.Items)
	if len(running) == 0 {
		return "", refuse(http.StatusNotFound, NotFound, "no s1u-robot Pod runs on "+node)
	}
	return running[0].Name, nil
}

// RunningPods are the Pods that run and are not being deleted.
func RunningPods(pods []corev1.Pod) []corev1.Pod {
	return slices.DeleteFunc(pods, func(pod corev1.Pod) bool {
		return pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning
	})
}

// RunningPodsOf are the RunningPods that the robot Addon's DaemonSet made, and no other Pod with its labels.
func RunningPodsOf(addon *appsv1.DaemonSet, pods []corev1.Pod) []corev1.Pod {
	return slices.DeleteFunc(RunningPods(pods), func(pod corev1.Pod) bool { return !metav1.IsControlledBy(&pod, addon) })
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
