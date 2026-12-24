package stations

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// CameraRoutes binds the read-only camera and station-log handlers to the Gateway.
type CameraRoutes struct {
	AuthorizeNode func(*gin.Context, string, string) bool
	ReadMember    MemberReader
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
	nodes.GET("/:name/cameras/:camera/stream", r.cameraStream)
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

// cameras answers GET /api/v1/rlinf.io/v1alpha1/nodes/{name}/cameras[/<picture>.jpg]: what the robot's camera service
// answers (its state, a view's newest JPEG or the wall's), passed on as it comes. Anyone signed in may look, as anyone
// may claim a robot.
func (r CameraRoutes) cameras(c *gin.Context) {
	path, ok := r.cameraPath(c, false)
	if !ok {
		return
	}
	agent, ok := r.robotCluster(c)
	if !ok {
		return
	}
	answer, refused := r.openCamera(c, agent, path)
	if refused != nil {
		r.RespondError(c, refused.status, refused.kind, refused.message)
		return
	}
	defer func() { _ = answer.Body.Close() }()
	relayCameraAnswer(c, answer)
}

// cameraStream answers GET …/nodes/{name}/cameras/{view|wall}/stream: the camera service's stream part by part, or over
// a WebSocket frame by frame (openCameraViewer).
func (r CameraRoutes) cameraStream(c *gin.Context) {
	path, ok := r.cameraPath(c, true)
	if !ok {
		return
	}
	query := url.Values{}
	for _, name := range []string{"fps", "scale", "kbps"} {
		if value := c.Query(name); value != "" {
			query.Set(name, value)
		}
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	release, admitted := r.AdmitStream(c)
	if !admitted {
		return
	}
	defer release()
	agent, ok := r.robotCluster(c)
	if !ok {
		return
	}
	refuse, relay := r.RespondError, func(stream *http.Response) { relayCameraAnswer(c, stream) }
	if websocket.IsWebSocketUpgrade(c.Request) {
		viewer, ok := openCameraViewer(c)
		if !ok {
			return
		}
		defer viewer.close()
		// From here a refusal is the WebSocket's close, and the requests to the cluster end with the viewer.
		refuse, relay = viewer.refuse, func(stream *http.Response) { viewer.relay(stream.Body) }
	}
	answer, refused := r.openCamera(c, agent, path)
	if refused != nil {
		refuse(c, refused.status, refused.kind, refused.message)
		return
	}
	defer func() { _ = answer.Body.Close() }()
	relay(answer)
}

// cameraPath is the camera service's path of the request, or it answers that there is none.
func (r CameraRoutes) cameraPath(c *gin.Context, stream bool) (string, bool) {
	path, ok := RobotCameraPath(c.Param("camera"), stream)
	if !ok {
		r.RespondError(c, http.StatusNotFound, NotFound, "a robot's cameras are /cameras, /cameras/<view>.jpg, /cameras/<view>/stream, /cameras/wall.jpg and /cameras/wall/stream; the views are "+strings.Join(robotCameraViews, ", "))
	}
	return path, ok
}

// openCamera asks the camera service on the request's node; the caller closes its answer.
func (r CameraRoutes) openCamera(c *gin.Context, agent, path string) (*http.Response, *refusal) {
	ctx := c.Request.Context()
	pod, refused := r.robotAddonPod(ctx, agent, c.Param("name"))
	if refused != nil {
		return nil, refused
	}
	answer, err := r.ReadMember(ctx, agent, fmt.Sprintf("%s/%s:%s/proxy%s", robotAddonPods, pod, RobotCameraPort, path))
	if err != nil {
		return nil, badGateway("the robot's cameras: %v", err)
	}
	if answer.StatusCode != http.StatusOK {
		defer func() { _ = answer.Body.Close() }()
		return nil, cameraRefusal(answer)
	}
	return answer, nil
}

// cameraRefusal maps the camera service's refusal to the Gateway's: its {"detail"}, or the API server's Status
// {"message"} when it does not reach the Pod.
func cameraRefusal(answer *http.Response) *refusal {
	var refused struct{ Detail, Message string }
	body, _ := io.ReadAll(io.LimitReader(answer.Body, 4096))
	_ = json.Unmarshal(body, &refused)
	message := cmp.Or(refused.Detail, refused.Message, strings.TrimSpace(string(body)))
	switch answer.StatusCode {
	case http.StatusBadRequest:
		return &refusal{answer.StatusCode, InvalidRequest, message}
	case http.StatusNotFound:
		return &refusal{answer.StatusCode, NotFound, message}
	case http.StatusServiceUnavailable:
		return &refusal{answer.StatusCode, UpstreamUnavailable, message}
	}
	return badGateway("the robot's cameras: HTTP %d: %s", answer.StatusCode, message)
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
