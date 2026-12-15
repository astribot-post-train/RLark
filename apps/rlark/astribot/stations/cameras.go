package stations

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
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
)

// CameraRoutes binds the read-only camera and station-log handlers to the Gateway.
type CameraRoutes struct {
	AuthorizeNode func(*gin.Context, string, string) bool
	ReadMember    func(context.Context, string, string) (*http.Response, error)
	RespondError  func(*gin.Context, int, ErrorKind, string)
	// AdmitStream holds a place for one live stream, or answers the request itself and says no.
	AdmitStream func(*gin.Context) (release func(), ok bool)
}

// Register mounts camera routes and applies the operator guard to station logs.
func (r CameraRoutes) Register(nodes gin.IRouter, requireOperator gin.HandlerFunc) {
	nodes.GET("/:name/hardware-history", requireOperator, r.hardwareHistory)
	nodes.GET("/:name/hardware-summary", requireOperator, r.hardwareSummary)
	nodes.GET("/:name/station-logs", requireOperator, r.stationLogs)
	nodes.GET("/:name/cameras", r.cameras)
	nodes.GET("/:name/cameras/:camera", r.cameras)
	nodes.GET("/:name/cameras/:camera/stream", r.cameras)
}

// robotCameraViews are the views a robot may have, in the order of its camera wall (head, torso / wrist_left,
// wrist_right); a body has some of them.
var robotCameraViews = []string{"head", "torso", "wrist_left", "wrist_right"}

// IsRobotCameraView reports whether view names a single robot camera.
func IsRobotCameraView(view string) bool {
	return slices.Contains(robotCameraViews, view)
}

// RobotCameraPath is the camera service's path of a route's camera segment, and whether it is one of the
// robot's: /cameras, /cameras/<view>.jpg, /cameras/<view>/stream, /cameras/wall.jpg, /cameras/wall/stream.
func RobotCameraPath(camera string, stream bool) (string, bool) {
	switch {
	case camera == "":
		return "/cameras", true
	case stream:
		return "/cameras/" + camera + "/stream", camera == "wall" || IsRobotCameraView(camera)
	}
	view, image := strings.CutSuffix(camera, ".jpg")
	return "/cameras/" + camera, image && (view == "wall" || IsRobotCameraView(view))
}

// cameras answers GET /api/v1/rlinf.io/v1alpha1/nodes/{name}/cameras[/…]: what the robot's camera
// service answers (its state, a view's newest JPEG or its stream, the wall), passed on as it comes, a stream part by
// part, or over a WebSocket frame by frame (openCameraViewer). Anyone signed in may look, as anyone may claim a robot.
func (r CameraRoutes) cameras(c *gin.Context) {
	stream := strings.HasSuffix(c.FullPath(), "/stream")
	path, ok := RobotCameraPath(c.Param("camera"), stream)
	if !ok {
		r.RespondError(c, http.StatusNotFound, NotFound, "a robot's cameras are /cameras, /cameras/<view>.jpg, /cameras/<view>/stream, /cameras/wall.jpg and /cameras/wall/stream; the views are "+strings.Join(robotCameraViews, ", "))
		return
	}
	// A stream passes on the queries it takes.
	query := url.Values{}
	for _, name := range []string{"fps", "scale", "kbps"} {
		if value := c.Query(name); stream && value != "" {
			query.Set(name, value)
		}
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	if stream {
		release, admitted := r.AdmitStream(c)
		if !admitted {
			return
		}
		defer release()
	}
	agent, ok := r.robotCluster(c)
	if !ok {
		return
	}
	var viewer *cameraViewer
	if stream && websocket.IsWebSocketUpgrade(c.Request) {
		// From here a refusal is the WebSocket's close, and the requests to the cluster end with the viewer.
		if viewer, ok = openCameraViewer(c); !ok {
			return
		}
		defer viewer.close()
		r.RespondError = viewer.refuse
	}
	pod, ok := r.robotAddonPod(c, agent)
	if !ok {
		return
	}

	answer, err := r.ReadMember(c.Request.Context(), agent, fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:%s/proxy%s",
		RobotAddonNamespace, pod, RobotCameraPort, path))
	if err != nil {
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, fmt.Sprintf("the robot's cameras: %v", err))
		return
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusOK {
		status, kind, message := cameraRefusal(answer)
		r.RespondError(c, status, kind, message)
		return
	}
	if viewer != nil {
		viewer.relay(answer.Body)
		return
	}
	relayCameraAnswer(c, answer)
}

// cameraRefusal maps the camera service's refusal to the Gateway's: its {"detail"}, or the API server's Status
// {"message"} when it does not reach the Pod.
func cameraRefusal(answer *http.Response) (int, ErrorKind, string) {
	var refused struct{ Detail, Message string }
	body, _ := io.ReadAll(io.LimitReader(answer.Body, 4096))
	_ = json.Unmarshal(body, &refused)
	message := cmp.Or(refused.Detail, refused.Message, strings.TrimSpace(string(body)))
	switch answer.StatusCode {
	case http.StatusBadRequest:
		return answer.StatusCode, InvalidRequest, message
	case http.StatusNotFound:
		return answer.StatusCode, NotFound, message
	case http.StatusServiceUnavailable:
		return answer.StatusCode, UpstreamUnavailable, message
	}
	return http.StatusBadGateway, UpstreamUnavailable, fmt.Sprintf("the robot's cameras: HTTP %d: %s", answer.StatusCode, message)
}

// relayCameraAnswer passes the camera service's answer on as it comes, a stream part by part.
func relayCameraAnswer(c *gin.Context, answer *http.Response) {
	for _, header := range []string{"Content-Type", "Content-Length", "X-Age-Seconds"} {
		if value := answer.Header.Get(header); value != "" {
			c.Header(header, value)
		}
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no") // the console's nginx passes each part of a stream on as it comes
	c.Status(http.StatusOK)
	c.Writer.Flush() // the headers at once: a stream's viewer knows it is there before its first part
	buffer := make([]byte, 64<<10)
	for {
		n, err := answer.Body.Read(buffer)
		if n > 0 {
			if _, err := c.Writer.Write(buffer[:n]); err != nil {
				return // the viewer left
			}
			c.Writer.Flush()
		}
		if err != nil {
			return // the end, or the robot's side gone: the viewer sees the stream end
		}
	}
}

// RunningRobotAddon looks up the authorized node and the standing robot Addon Pod on it.
func (r CameraRoutes) RunningRobotAddon(c *gin.Context) (string, string, bool) {
	agent, ok := r.robotCluster(c)
	if !ok {
		return "", "", false
	}
	pod, ok := r.robotAddonPod(c, agent)
	return agent, pod, ok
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

// robotAddonPod is the node's camera service: its s1u-robot Pod that runs.
func (r CameraRoutes) robotAddonPod(c *gin.Context, agent string) (string, bool) {
	ctx, name := c.Request.Context(), c.Param("name")
	listed, err := r.ReadMember(ctx, agent, fmt.Sprintf("/api/v1/namespaces/%s/pods?%s", RobotAddonNamespace,
		url.Values{"labelSelector": {RobotAddonSelector}, "fieldSelector": {"spec.nodeName=" + name}}.Encode()))
	if err != nil {
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, fmt.Sprintf("the cluster's Pods: %v", err))
		return "", false
	}
	var pods corev1.PodList
	err = json.NewDecoder(listed.Body).Decode(&pods)
	_ = listed.Body.Close()
	if listed.StatusCode != http.StatusOK || err != nil {
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, fmt.Sprintf("the cluster's Pods: HTTP %d", listed.StatusCode))
		return "", false
	}
	running := slices.IndexFunc(pods.Items, func(pod corev1.Pod) bool {
		return pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodRunning
	})
	if running < 0 {
		r.RespondError(c, http.StatusNotFound, NotFound, "no s1u-robot Pod runs on "+name)
		return "", false
	}
	return pods.Items[running].Name, true
}

// stationLogs reads the bounded tail of the standing Station container.
func (r CameraRoutes) stationLogs(c *gin.Context) {
	agent, pod, ok := r.RunningRobotAddon(c)
	if !ok {
		return
	}
	path := fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/log?container=station&tailLines=200&limitBytes=131072",
		RobotAddonNamespace, pod)
	answer, err := r.ReadMember(c.Request.Context(), agent, path)
	if err != nil {
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, fmt.Sprintf("Station logs: %v", err))
		return
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusOK {
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, fmt.Sprintf("Station logs: HTTP %d", answer.StatusCode))
		return
	}
	logs, err := io.ReadAll(io.LimitReader(answer.Body, 131072))
	if err != nil {
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, fmt.Sprintf("Station logs: %v", err))
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"logs": string(logs)})
}
