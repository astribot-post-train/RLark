package stationops

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/http/httptest"
	"net/textproto"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

func TestCameraStreamRelaysValidatedFrames(t *testing.T) {
	var source bytes.Buffer
	upstream := multipart.NewWriter(&source)
	if err := upstream.SetBoundary("s1ucamera"); err != nil {
		t.Fatal(err)
	}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd9}
	for range 2 {
		part, err := upstream.CreatePart(textproto.MIMEHeader{"Content-Type": {"image/jpeg"}, "Content-Length": {"4"}})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(jpeg)
	}
	_ = upstream.Close()
	target := httptest.NewRecorder()
	if err := relayCameraFrames(target, &source); err != nil {
		t.Fatal(err)
	}
	kind, params, err := mime.ParseMediaType(target.Header().Get("Content-Type"))
	if err != nil || kind != "multipart/x-mixed-replace" || !target.Flushed {
		t.Fatalf("camera response did not stream: %s, %v", kind, err)
	}
	reader := multipart.NewReader(target.Body, params["boundary"])
	for range 2 {
		part, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(part)
		if !bytes.Equal(body, jpeg) {
			t.Fatalf("unexpected frame %v", body)
		}
	}
	if err := relayCameraFrames(httptest.NewRecorder(), bytes.NewBufferString("<html>")); err == nil {
		t.Fatal("non-MJPEG upstream was accepted as a successful stream")
	}
}

func TestObservedOperationDoesNotUseUnrelatedDeviceResult(t *testing.T) {
	node := &corev1.Node{}
	node.Annotations = map[string]string{
		"station.rlark.io/operator-hold-report": `{"request_id":"old","phase":"arrived"}`,
	}
	command := Command{Request: Request{ID: "current"}, Kind: "pose-hold"}
	if state := observedOperation(command, time.Now(), node); state != "" {
		t.Fatalf("other gesture reported %s", state)
	}
	node.Annotations["station.rlark.io/operator-hold-report"] = `{"request_id":"current","phase":"stopped"}`
	if state := observedOperation(command, time.Now(), node); state != "stopped" {
		t.Fatalf("verified stop reported %s", state)
	}
}

func TestCommandNeverDeliveredReportsExpired(t *testing.T) {
	issued := time.Now().Add(-2 * time.Minute)
	for _, one := range []struct {
		kind     commandKind
		delivery ExecutionState
		want     string
	}{
		{"power", ExecutionPending, "expired"},
		{"machine-restart", ExecutionPending, "expired"},
		{"machine-restart", ExecutionSucceeded, "delivered"},
		{"power", ExecutionSucceeded, "observation-timeout"},
		{"pose-hold", ExecutionPending, "observation-timeout"},
	} {
		if state := deliveredOperation(Command{Kind: one.kind}, issued, one.delivery); state != one.want {
			t.Errorf("%s %s: %s, want %s", one.kind, one.delivery, state, one.want)
		}
	}
}
