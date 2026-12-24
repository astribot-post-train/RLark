package stations

import (
	"context"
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
	RobotAddonName      = "s1u-robot"
	RobotAddonSelector  = "app.kubernetes.io/name=" + RobotAddonName

	robotAddonPods = "/api/v1/namespaces/" + RobotAddonNamespace + "/pods"
)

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
		r.RespondError.refusal(c, refused)
	}
	return agent, pod, refused == nil
}

// robotAddonPod is the s1u-robot Pod that runs on the node, by its labels alone: reading the DaemonSet as well would
// delay every picture.
func (r CameraRoutes) robotAddonPod(ctx context.Context, agent, node string) (string, *refusal) {
	pods, status, err := r.ReadMember.robotAddonPodsOn(ctx, agent, node)
	if status == 0 {
		return "", badGateway("the cluster's Pods: %v", err)
	}
	if err != nil {
		return "", badGateway("the cluster's Pods: HTTP %d", status)
	}
	running := runningPods(pods)
	if len(running) == 0 {
		return "", refuse(http.StatusNotFound, NotFound, "no s1u-robot Pod runs on "+node)
	}
	return running[0].Name, nil
}

// InstalledRobotAddonPod is the running Pod on the node that the robot Addon's DaemonSet made, the only source of body
// state; "" while the Addon or such a Pod is absent.
func (read MemberReader) InstalledRobotAddonPod(ctx context.Context, agent, node string) (string, error) {
	var addon appsv1.DaemonSet
	status, err := read.readObject(ctx, agent, "/apis/apps/v1/namespaces/"+RobotAddonNamespace+"/daemonsets/"+RobotAddonName, noReadLimit, &addon)
	if status == http.StatusNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	pods, _, err := read.robotAddonPodsOn(ctx, agent, node)
	if err != nil {
		return "", err
	}
	return RobotAddonPod(&addon, pods), nil
}

// robotAddonPodsOn lists the robot Addon's Pods on a node; the status is 0 when no answer came.
func (read MemberReader) robotAddonPodsOn(ctx context.Context, agent, node string) ([]corev1.Pod, int, error) {
	query := url.Values{"labelSelector": {RobotAddonSelector}, "fieldSelector": {"spec.nodeName=" + node}}
	var pods corev1.PodList
	status, err := read.readObject(ctx, agent, robotAddonPods+"?"+query.Encode(), noReadLimit, &pods)
	return pods.Items, status, err
}

// runningPods are the Pods that run and are not being deleted.
func runningPods(pods []corev1.Pod) []corev1.Pod {
	return slices.DeleteFunc(pods, func(pod corev1.Pod) bool {
		return pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning
	})
}

// RobotAddonPod is, among a node's Pods, the running one that the robot Addon's DaemonSet made, and no other with its
// labels; "" without one. The DaemonSet replaces its Pod only once it is deleted, so a node has at most one.
func RobotAddonPod(addon *appsv1.DaemonSet, onNode []corev1.Pod) string {
	for _, pod := range runningPods(onNode) {
		if metav1.IsControlledBy(&pod, addon) {
			return pod.Name
		}
	}
	return ""
}

// BodySnapshotLimit bounds, in bytes, what the robot Addon answers at BodySnapshotPath.
const (
	BodySnapshotPath  = "/body-state"
	BodySnapshotLimit = 32 << 10
)

// BodySnapshotSource says which protocol a body snapshot is in and which Node instance it is of.
type BodySnapshotSource struct {
	Version int    `json:"version"`
	NodeUID string `json:"nodeUID"`
}

// Is says whether the snapshot is a readable one of that Node instance.
func (source BodySnapshotSource) Is(nodeUID string) bool {
	return source.Version == 1 && source.NodeUID == nodeUID
}
