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
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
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
	if err != nil {
		return "", errors.New("robot add-on pods unavailable")
	}
	owned := stations.RunningPodsOf(addon, pods.Items)
	switch len(owned) {
	case 0:
		return "", errors.New("robot add-on is unavailable")
	case 1:
		return owned[0].Name, nil
	}
	return "", errors.New("robot add-on ownership is ambiguous")
}

func (h ReadRoutes) body(w http.ResponseWriter, r *http.Request) {
	target, stream, err := h.media(r, "/body-state", false)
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
	httpjson.Write(w, http.StatusOK, map[string]any{"state": "available", "snapshot": json.RawMessage(raw)})
}

func (h ReadRoutes) camera(w http.ResponseWriter, r *http.Request) {
	path, ok := stations.RobotCameraPath(r.PathValue("view"), false)
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, stream, err := h.media(r, path, false)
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
	contentType, valid := "image/jpeg", bytes.HasPrefix(raw, jpegMagic)
	if r.PathValue("view") == "" {
		contentType, valid = "application/json", json.Valid(raw)
	}
	if !valid {
		http.Error(w, "unexpected camera response", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(raw)
}

func (h ReadRoutes) cameraStream(w http.ResponseWriter, r *http.Request) {
	path, ok := stations.RobotCameraPath(r.PathValue("view"), true)
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, stream, err := h.media(r, path, true)
	if err != nil {
		respondLookup(w, err)
		return
	}
	defer stream.Close()
	if err := relayCameraFrames(w, stream); err != nil {
		http.Error(w, "camera did not provide a JPEG stream", http.StatusBadGateway)
	}
}

var jpegMagic = []byte{0xff, 0xd8, 0xff}

// relayCameraFrames relays only validated JPEG parts of the S1U camera protocol. It returns
// an error only when not one frame was sent; after that a broken source or viewer just ends the stream.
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
	if err != nil {
		return nil, err
	}
	isJPEG := part.Header.Get("Content-Type") == "image/jpeg" && bytes.HasPrefix(frame, jpegMagic)
	if !isJPEG || len(frame) > limit {
		return nil, errors.New("invalid camera JPEG frame")
	}
	return frame, nil
}

// media opens what the robot's camera service answers at path. A connection is bounded, a stream's
// too: opening the next one checks the session and the Node's identity again.
func (h ReadRoutes) media(r *http.Request, path string, streaming bool) (target Target, stream io.ReadCloser, err error) {
	timeout := 5 * time.Second
	if streaming {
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
	if streaming {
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
