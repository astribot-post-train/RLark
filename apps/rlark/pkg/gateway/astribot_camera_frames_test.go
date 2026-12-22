package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// cameraFramesGateway serves one robot whose head camera sends the parts given, one stream per user.
func cameraFramesGateway(t *testing.T, parts <-chan string) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{
				{ObjectMeta: metav1.ObjectMeta{Name: "s1u-robot-x7k2p"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}})
		case strings.HasSuffix(r.URL.Path, "/head/stream"):
			w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=s1ucamera")
			w.(http.Flusher).Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case part, ok := <-parts:
					if !ok {
						return
					}
					_, _ = io.WriteString(w, part)
					w.(http.Flusher).Flush()
				}
			}
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"detail": "no frame yet"}`)
		}
	}))
	t.Cleanup(upstream.Close)
	return cameraFramesGatewayOn(t, upstream.URL)
}

func cameraFramesGatewayOn(t *testing.T, server string) string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	g := &Gateway{config: Config{ServerAddress: server, AstribotConfig: AstribotConfig{CameraMaxLiveStreams: 2, CameraMaxLiveStreamsPerUser: 1}}, serverTransport: http.DefaultTransport.(*http.Transport),
		accessors: map[string]*resourceAccessor{"nodes": {get: func(_ context.Context, namespace, name string, _ metav1.GetOptions) (any, error) {
			if name != "s1u-03-x86" {
				return nil, apierrors.NewNotFound(schema.GroupResource{Group: "rlinf.io", Resource: "nodes"}, name)
			}
			return &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}, nil
		}}}}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set(authSubjectKey, c.GetHeader("X-Test-Auth-Subject")) })
	g.registerRobotRoutes(router.Group("/nodes"))
	gateway := httptest.NewServer(router)
	t.Cleanup(gateway.Close)
	return "ws" + strings.TrimPrefix(gateway.URL, "http") + "/nodes/"
}

func dialCamera(url, user string, header http.Header) (*websocket.Conn, *http.Response, error) {
	header = header.Clone()
	if header == nil {
		header = http.Header{}
	}
	header.Set("X-Test-Auth-Subject", user)
	conn, response, err := websocket.DefaultDialer.Dial(url, header)
	if response != nil {
		_ = response.Body.Close()
	}
	return conn, response, err
}

func cameraPart(body string) string {
	return fmt.Sprintf("--s1ucamera\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\nX-Age-Seconds: 0.04\r\nX-Camera-Capture-Ms: 1795000000000.123\r\n\r\n%s\r\n", len(body), body)
}

func readCameraFrame(t *testing.T, conn *websocket.Conn) (header, jpeg string) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	kind, message, err := conn.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage {
		t.Fatalf("frame: kind %d: %v", kind, err)
	}
	header, jpeg, _ = strings.Cut(string(message), "\r\n\r\n")
	return header, jpeg
}

func TestACameraStreamOverAWebSocketIsFramesUnderTheStreamLimits(t *testing.T) {
	parts := make(chan string)
	base := cameraFramesGateway(t, parts)
	head := base + "s1u-03-x86/cameras/head/stream?namespace=rlark-robot&fps=15"
	conn, _, err := dialCamera(head, "alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	// A frame is there at once, without the boundary that comes with the next; its JPEG may hold boundary-like bytes.
	for _, jpeg := range []string{"\xff\xd8one\r\n--s1ucamera\r\n\r\n\xff\xd9", "two"} {
		parts <- cameraPart(jpeg)
		header, got := readCameraFrame(t, conn)
		if got != jpeg || !strings.Contains(header, "X-Age-Seconds: 0.04") || !strings.Contains(header, "X-Camera-Capture-Ms: 1795000000000.123") {
			t.Fatalf("frame %q: %q %q", jpeg, header, got)
		}
	}

	// What the Gateway itself refuses is refused before the upgrade, as HTTP: the stream limits, the node, another origin.
	for label, refused := range map[string]struct {
		url, user string
		header    http.Header
		want      int
	}{
		"per-user limit": {head, "alice", nil, http.StatusTooManyRequests},
		"no such node":   {base + "s1u-09-x86/cameras/head/stream?namespace=rlark-robot", "bob", nil, http.StatusNotFound},
		"other origin":   {head, "bob", http.Header{"Origin": {"http://elsewhere.example"}}, http.StatusForbidden},
	} {
		_, response, err := dialCamera(refused.url, refused.user, refused.header)
		if err == nil || response == nil || response.StatusCode != refused.want {
			t.Fatalf("%s: %v %v, want %d", label, response, err, refused.want)
		}
	}

	// What the robot refuses is refused by the close of an open WebSocket.
	torso, _, err := dialCamera(base+"s1u-03-x86/cameras/torso/stream?namespace=rlark-robot", "bob", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = torso.Close() }()
	_ = torso.SetReadDeadline(time.Now().Add(2 * time.Second))
	var refusal *websocket.CloseError
	if _, _, err := torso.ReadMessage(); !errors.As(err, &refusal) || refusal.Code != 4503 || refusal.Text != "no frame yet" {
		t.Fatalf("robot refuses: %v", err)
	}

	// The viewer's leaving gives its place back, though the robot sends nothing that would show it.
	_ = conn.Close()
	for deadline := time.Now().Add(time.Second); ; {
		again, _, err := dialCamera(head, "alice", nil)
		if err == nil {
			// The robot's side ending ends the WebSocket.
			close(parts)
			_ = again.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, _, err := again.ReadMessage(); err == nil {
				t.Fatal("the stream did not end with the robot's")
			}
			_ = again.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the place was not given back: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestARobotThatDoesNotAnswerDoesNotHoldUpTheHandshake(t *testing.T) {
	asked, left := make(chan struct{}, 1), make(chan struct{})
	unreachable := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		<-r.Context().Done()
		close(left)
	}))
	t.Cleanup(unreachable.Close)
	conn, _, err := dialCamera(cameraFramesGatewayOn(t, unreachable.URL)+"s1u-03-x86/cameras/head/stream?namespace=rlark-robot", "alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-asked
	// The viewer's leaving ends the request to the robot's cluster, so its place is not held until that times out.
	_ = conn.Close()
	select {
	case <-left:
	case <-time.After(2 * time.Second):
		t.Fatal("the request outlived its viewer")
	}
}

func TestARobotThatDoesNotAnswerIsTheStreamsCloseCodeAndGivesThePlaceBack(t *testing.T) {
	unreachable := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(unreachable.Close)
	stream := cameraFramesGatewayOn(t, unreachable.URL) + "s1u-03-x86/cameras/head/stream?namespace=rlark-robot"
	for range 2 {
		conn, _, err := dialCamera(stream, "alice", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
		var refusal *websocket.CloseError
		if _, _, err := conn.ReadMessage(); !errors.As(err, &refusal) || refusal.Code != 4504 || refusal.Text != "the robot did not answer within 5s" {
			t.Fatalf("robot does not answer: %v", err)
		}
		time.Sleep(100 * time.Millisecond) // the handler returns after its close frame
	}
}

func TestACameraStreamSaysWhyItsClusterCannotBeAskedWithoutInternalURLs(t *testing.T) {
	closed := httptest.NewServer(nil)
	closed.Close()
	conn, _, err := dialCamera(cameraFramesGatewayOn(t, closed.URL)+"s1u-03-x86/cameras/head/stream?namespace=rlark-robot", "alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var refusal *websocket.CloseError
	if _, _, err := conn.ReadMessage(); !errors.As(err, &refusal) || refusal.Code != 4502 ||
		!strings.HasPrefix(refusal.Text, "the cluster's Pods: dial tcp") || !strings.HasSuffix(refusal.Text, "connection refused") {
		t.Fatalf("cluster does not answer: %v", err)
	}
}

func TestASlowCameraViewerMissesFramesAndGetsTheNewest(t *testing.T) {
	parts := make(chan string)
	conn, _, err := dialCamera(cameraFramesGateway(t, parts)+"s1u-03-x86/cameras/head/stream?namespace=rlark-robot", "alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for i := 1; i <= 3; i++ {
		parts <- cameraPart(fmt.Sprint(i))
		if _, got := readCameraFrame(t, conn); got != fmt.Sprint(i) {
			t.Fatalf("frame %d: %q", i, got)
		}
	}
	// Three are taken but not answered: what follows waits as one frame, the newest.
	for i := 4; i <= 40; i++ {
		parts <- cameraPart(fmt.Sprint(i))
	}
	time.Sleep(200 * time.Millisecond)
	for range 2 {
		if err := conn.WriteMessage(websocket.TextMessage, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, got := readCameraFrame(t, conn); got != "40" {
		t.Fatalf("after a pause the viewer got frame %q, want the newest", got)
	}
	parts <- cameraPart("41")
	if _, got := readCameraFrame(t, conn); got != "41" {
		t.Fatalf("got frame %q, want the next one", got)
	}
}
