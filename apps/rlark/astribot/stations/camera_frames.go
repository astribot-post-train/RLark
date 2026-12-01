package stations

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// A browser opens six HTTP/1.1 connections to a host, so live pictures over plain HTTP would leave none to the page's
// own requests (a robot's power among them). Over a WebSocket they use none of the six.
const (
	cameraFrameMaxBytes = 16 << 20
	// How many frames a viewer may have been sent and not yet taken: enough for 30 fps at a round trip of 100 ms.
	cameraFramesInFlight = 3
	cameraViewerTimeout  = 15 * time.Second
)

// The default origin check takes only a page of the Host it is asked at, as for the Pod terminal.
var cameraUpgrader = websocket.Upgrader{}

// relayCameraFrames passes a robot's camera stream on as WebSocket messages, one frame each: the part's headers, an
// empty line and the JPEG. The viewer answers each frame it has taken with a message; one that is behind misses
// frames and then gets the newest one, so none is queued for it.
func relayCameraFrames(c *gin.Context, stream io.Reader) {
	conn, err := cameraUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return // the upgrader answered
	}
	defer func() { _ = conn.Close() }()

	latest := make(chan []byte, 1)
	go func() {
		defer close(latest)
		parts := textproto.NewReader(bufio.NewReaderSize(stream, 64<<10))
		for {
			frame, err := nextCameraFrame(parts)
			if err != nil {
				return
			}
			select {
			case <-latest:
			default:
			}
			latest <- frame
		}
	}()

	credits := make(chan struct{}, cameraFramesInFlight)
	for range cameraFramesInFlight {
		credits <- struct{}{}
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		conn.SetReadLimit(64)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(cameraViewerTimeout))
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
			select {
			case credits <- struct{}{}:
			default:
			}
		}
	}()

	for {
		select {
		case <-gone:
			return
		case <-credits:
		}
		select {
		case <-gone:
			return
		case frame, ok := <-latest:
			if !ok {
				return // the robot's side is gone: the viewer sees the stream end
			}
			_ = conn.SetWriteDeadline(time.Now().Add(cameraViewerTimeout))
			if conn.WriteMessage(websocket.BinaryMessage, frame) != nil {
				return
			}
		}
	}
}

// nextCameraFrame reads one part of the camera service's multipart stream by its Content-Length, without waiting for
// the boundary after it, which comes only with the next frame.
func nextCameraFrame(parts *textproto.Reader) ([]byte, error) {
	for boundary := ""; boundary == ""; {
		line, err := parts.ReadLine()
		if err != nil {
			return nil, err
		}
		boundary = line
	}
	header, err := parts.ReadMIMEHeader()
	if err != nil {
		return nil, err
	}
	size, err := strconv.Atoi(header.Get("Content-Length"))
	if err != nil || size <= 0 || size > cameraFrameMaxBytes {
		return nil, fmt.Errorf("camera frame of Content-Length %q", header.Get("Content-Length"))
	}
	var frame bytes.Buffer
	_ = http.Header(header).Write(&frame)
	frame.WriteString("\r\n")
	if _, err := io.CopyN(&frame, parts.R, int64(size)); err != nil {
		return nil, err
	}
	return frame.Bytes(), nil
}
