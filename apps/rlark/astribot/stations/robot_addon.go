package stations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"

	"github.com/gin-gonic/gin"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

// A robot's cameras are served by its model Addon (s1u-robot's video container, astribot/s1u/device/cameras.py) on
// the node's address, read-only; the Gateway reaches them through the member cluster's API server, as a proxy of that
// Pod, and decides who may look.
const (
	RobotAddonSelector = "app.kubernetes.io/name=s1u-robot"

	robotAddonDaemonSet = "/apis/apps/v1/namespaces/rlark-system/daemonsets/s1u-robot"
	robotAddonPods      = "/api/v1/namespaces/rlark-system/pods"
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
		r.RespondRefusal(c, refused)
	}
	return agent, pod, refused == nil
}

// robotAddonPod is the s1u-robot Pod that runs on the node, by its labels alone: reading the DaemonSet as well would
// delay every picture.
func (r CameraRoutes) robotAddonPod(ctx context.Context, agent, node string) (string, *refuse.Refusal) {
	pods, status, err := r.ReadMember.robotAddonPodsOn(ctx, agent, node)
	if status == 0 {
		return "", refuse.Unavailable(fmt.Sprintf("the cluster's Pods: %v", err))
	}
	if err != nil {
		return "", refuse.Unavailable(fmt.Sprintf("the cluster's Pods: HTTP %d", status))
	}
	running := runningPods(pods)
	if len(running) == 0 {
		return "", refuse.New(http.StatusNotFound, "", "no s1u-robot Pod runs on "+node)
	}
	return running[0].Name, nil
}

// InstalledRobotAddonPod is the running Pod on the node that the robot Addon's DaemonSet made, and no other with its
// labels: the only source of body state. "" while the Addon or such a Pod is absent. The DaemonSet replaces its Pod only
// once it is deleted, so a node has at most one.
func (read MemberReader) InstalledRobotAddonPod(ctx context.Context, agent, node string) (string, error) {
	var addon appsv1.DaemonSet
	status, err := read.readObject(ctx, agent, robotAddonDaemonSet, noReadLimit, &addon)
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
	for _, pod := range runningPods(pods) {
		if metav1.IsControlledBy(&pod, &addon) {
			return pod.Name, nil
		}
	}
	return "", nil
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

const (
	BodySnapshotPath  = "/body-state"
	bodySnapshotLimit = 32 << 10
)

// ReadBodySnapshot reads what the robot Addon answers at BodySnapshotPath; ok when it is a readable snapshot of that
// Node instance.
func ReadBodySnapshot(answer io.Reader, nodeUID string) (snapshot json.RawMessage, ok bool) {
	var source struct {
		Version int    `json:"version"`
		NodeUID string `json:"nodeUID"`
	}
	snapshot, err := io.ReadAll(io.LimitReader(answer, bodySnapshotLimit))
	readable := err == nil && json.Unmarshal(snapshot, &source) == nil && source.Version == 1
	return snapshot, readable && source.NodeUID == nodeUID
}
