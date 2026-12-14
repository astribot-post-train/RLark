package stationops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

// robotPod is the running s1u-robot Addon pod on node, through which a robot's body state and cameras are read.
func robotPod(ctx context.Context, client kubernetes.Interface, node string) (string, error) {
	s := stations.RobotAddonNamespace
	addon, err := client.AppsV1().DaemonSets(s).Get(ctx, "s1u-robot", metav1.GetOptions{})
	if err != nil || addon.DeletionTimestamp != nil {
		return "", errors.New("robot add-on identity unavailable")
	}
	pods, err := client.CoreV1().Pods(s).List(ctx, metav1.ListOptions{
		LabelSelector: stations.RobotAddonSelector, FieldSelector: "spec.nodeName=" + node,
	})
	if err != nil || pods.GetContinue() != "" {
		return "", errors.New("robot add-on pods unavailable")
	}
	name := ""
	for i := range pods.Items {
		pod := &pods.Items[i]
		owner := metav1.GetControllerOf(pod)
		if pod.Status.Phase != corev1.PodRunning || pod.DeletionTimestamp != nil || owner == nil ||
			owner.Kind != "DaemonSet" || owner.Name != addon.Name || owner.UID != addon.UID {
			continue
		}
		if name != "" {
			return "", errors.New("robot add-on ownership is ambiguous")
		}
		name = pod.Name
	}
	if name == "" {
		return "", errors.New("robot add-on is unavailable")
	}
	return name, nil
}

func (h ReadRoutes) body(w http.ResponseWriter, r *http.Request) {
	target, stream, err := h.media(r, "/body-state")
	if err != nil {
		respondLookup(w, err)
		return
	}
	defer stream.Close()
	var snapshot struct {
		Version int    `json:"version"`
		NodeUID string `json:"nodeUID"`
	}
	raw, err := io.ReadAll(io.LimitReader(stream, 32<<10))
	if err != nil || json.Unmarshal(raw, &snapshot) != nil || snapshot.Version != 1 || snapshot.NodeUID != target.NodeUID {
		http.Error(w, "body observation does not match this node", http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": "available", "snapshot": json.RawMessage(raw)})
}

func (h ReadRoutes) camera(w http.ResponseWriter, r *http.Request) {
	streaming := strings.HasSuffix(r.URL.Path, "/stream")
	path, ok := stations.RobotCameraPath(r.PathValue("view"), streaming)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if streaming {
		h.cameraStream(w, r, path)
		return
	}
	_, stream, err := h.media(r, path)
	if err != nil {
		respondLookup(w, err)
		return
	}
	defer stream.Close()
	raw, err := io.ReadAll(io.LimitReader(stream, (8<<20)+1))
	if err != nil || len(raw) > 8<<20 {
		http.Error(w, "camera reply unavailable", http.StatusBadGateway)
		return
	}
	contentType := "image/jpeg"
	if path == "/cameras" {
		contentType = "application/json"
	}
	if contentType == "application/json" && !json.Valid(raw) || contentType == "image/jpeg" && !bytes.HasPrefix(raw, jpegMagic) {
		http.Error(w, "unexpected camera response", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(raw)
}

var jpegMagic = []byte{0xff, 0xd8, 0xff}

// Relay only validated JPEG parts from the S1U camera protocol. Bounded
// connections require a fresh session and Node identity check on reconnect.
func (h ReadRoutes) cameraStream(w http.ResponseWriter, r *http.Request, path string) {
	_, stream, err := h.media(r, path)
	if err != nil {
		respondLookup(w, err)
		return
	}
	defer stream.Close()
	if err := relayCameraFrames(w, stream); err != nil {
		http.Error(w, "camera did not provide a JPEG stream", http.StatusBadGateway)
	}
}

// relayCameraFrames returns an error only when not one frame was sent; after that a
// broken source or viewer just ends the stream.
func relayCameraFrames(w http.ResponseWriter, stream io.Reader) error {
	const frameLimit = 2 << 20
	reader := multipart.NewReader(io.LimitReader(stream, 64<<20), "s1ucamera")
	writer := multipart.NewWriter(w)
	for sent := false; ; sent = true {
		frame, err := nextJPEG(reader, frameLimit)
		if err != nil {
			if sent {
				_ = writer.Close()
				return nil
			}
			return err
		}
		if !sent {
			w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+writer.Boundary())
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Accel-Buffering", "no")
		}
		headers := textproto.MIMEHeader{"Content-Type": {"image/jpeg"}, "Content-Length": {strconv.Itoa(len(frame))}}
		output, err := writer.CreatePart(headers)
		if err == nil {
			_, err = output.Write(frame)
		}
		if err != nil || http.NewResponseController(w).Flush() != nil {
			_ = writer.Close()
			return nil
		}
	}
}

func nextJPEG(reader *multipart.Reader, limit int) ([]byte, error) {
	part, err := reader.NextPart()
	if err != nil {
		return nil, err
	}
	frame, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
	if err == nil && (part.Header.Get("Content-Type") != "image/jpeg" || len(frame) > limit || !bytes.HasPrefix(frame, jpegMagic)) {
		err = errors.New("invalid camera JPEG frame")
	}
	return frame, err
}

func (h ReadRoutes) media(r *http.Request, path string) (target Target, stream io.ReadCloser, err error) {
	timeout := 5 * time.Second
	if strings.HasSuffix(path, "/stream") {
		timeout = 12 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer func() {
		if err != nil {
			cancel()
		}
	}()
	target, client, err := h.lookup(r.WithContext(ctx))
	if err != nil {
		return Target{}, nil, err
	}
	pod, err := robotPod(ctx, client, target.Name)
	if err != nil {
		return Target{}, nil, err
	}
	// The member credential only needs get on pods/proxy in the designated
	// Addon namespace. The caller cannot supply any part of this proxy path.
	request := client.CoreV1().RESTClient().Get().AbsPath("/api/v1/namespaces/" + stations.RobotAddonNamespace + "/pods/" + pod + ":" +
		stations.RobotCameraPort + "/proxy" + path)
	if strings.HasSuffix(path, "/stream") {
		request.Param("fps", "3")
	}
	body, err := request.Stream(ctx)
	if err != nil {
		return Target{}, nil, err
	}
	return target, cancelStream{ReadCloser: body, cancel: cancel}, nil
}

type cancelStream struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (s cancelStream) Close() error {
	defer s.cancel()
	return s.ReadCloser.Close()
}
