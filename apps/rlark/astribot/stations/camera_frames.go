package stations

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

// A browser opens six HTTP/1.1 connections to a host, so live pictures over plain HTTP would leave none to the page's
// own requests (a robot's power among them). Over a WebSocket they use none of the six.
const (
	cameraFrameMaxBytes = 16 << 20
	// How many frames a viewer may have been sent and not yet taken: enough for 30 fps at a round trip of 100 ms.
	cameraFramesInFlight = 3
	cameraViewerTimeout  = 15 * time.Second
	// How long the robot's cluster and the robot have to start the stream: less than the console waits for a frame
	// (8 s), so it learns why there is none.
	cameraDialTimeout = 5 * time.Second
)

// The default origin check takes only a page of the Host it is asked at, as for the Pod terminal.
var cameraUpgrader = websocket.Upgrader{}

// cameraViewer is one viewer's WebSocket. The browser lets only one WebSocket to a host be connecting at a time, so it
// is opened before anything is asked of the robot's cluster: a robot that does not answer holds up its own stream only.
type cameraViewer struct {
	conn    *websocket.Conn
	gone    <-chan struct{}
	dial    *time.Timer
	credits chan struct{}
}

// openCameraViewer upgrades the request. The viewer is gone once it closes or has sent nothing for
// cameraViewerTimeout; the request's context ends then, or when the stream has not started within cameraDialTimeout.
func openCameraViewer(c *gin.Context) (*cameraViewer, bool) {
	conn, err := cameraUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return nil, false // the upgrader answered
	}
	ctx, leave := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(ctx)
	v := &cameraViewer{
		conn: conn, gone: ctx.Done(), dial: time.AfterFunc(cameraDialTimeout, leave),
		credits: make(chan struct{}, cameraFramesInFlight),
	}
	for range cameraFramesInFlight {
		v.credits <- struct{}{}
	}
	go func() {
		defer leave()
		conn.SetReadLimit(64)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(cameraViewerTimeout))
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
			select {
			case v.credits <- struct{}{}:
			default:
			}
		}
	}()
	return v, true
}

func (v *cameraViewer) close() { _ = v.conn.Close() }

// refuse closes the WebSocket: the close code is 4000 and the refusal's HTTP status, the reason as much of the message
// as a control frame holds.
func (v *cameraViewer) refuse(refused *refuse.Refusal) {
	status, message := refused.Status, refused.Message
	if !v.dial.Stop() {
		status, message = http.StatusGatewayTimeout, fmt.Sprintf("the robot did not answer within %v", cameraDialTimeout)
	}
	reason := strings.ToValidUTF8(message[:min(len(message), 123)], "")
	_ = v.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4000+status, reason), time.Now().Add(cameraViewerTimeout))
}

// relay passes a robot's camera stream on as WebSocket messages, one frame each: the part's headers, an empty line and
// the JPEG. The viewer answers each frame it has taken with a message; one that is behind misses frames and then gets
// the newest one, so none is queued for it.
func (v *cameraViewer) relay(stream io.Reader) {
	v.dial.Stop()
	latest := latestCameraFrames(stream)
	for {
		select {
		case <-v.gone:
			return
		case <-v.credits:
		}
		select {
		case <-v.gone:
			return
		case frame, ok := <-latest:
			if !ok {
				return // the robot's side is gone: the viewer sees the stream end
			}
			_ = v.conn.SetWriteDeadline(time.Now().Add(cameraViewerTimeout))
			if v.conn.WriteMessage(websocket.BinaryMessage, frame) != nil {
				return
			}
		}
	}
}

// latestCameraFrames holds the newest frame of the stream not taken yet, and is closed when the stream ends.
func latestCameraFrames(stream io.Reader) <-chan []byte {
	latest := make(chan []byte, 1)
	go func() {
		defer close(latest)
		parts := textproto.NewReader(bufio.NewReaderSize(stream, 64<<10))
		for {
			header, jpeg, err := NextCameraFrame(parts, cameraFrameMaxBytes)
			if err != nil {
				return
			}
			select {
			case <-latest:
			default:
			}
			latest <- cameraMessage(header, jpeg)
		}
	}()
	return latest
}

// NextCameraFrame reads one part, of at most limit bytes, of the camera service's multipart stream by its
// Content-Length, without waiting for the boundary after it, which comes only with the next frame.
func NextCameraFrame(parts *textproto.Reader, limit int) (header textproto.MIMEHeader, jpeg []byte, err error) {
	for boundary := ""; boundary == ""; {
		line, err := parts.ReadLine()
		if err != nil {
			return nil, nil, err
		}
		boundary = line
	}
	header, err = parts.ReadMIMEHeader()
	if err != nil {
		return nil, nil, err
	}
	size, err := strconv.Atoi(header.Get("Content-Length"))
	if err != nil || size <= 0 || size > limit {
		return nil, nil, fmt.Errorf("camera frame of Content-Length %q", header.Get("Content-Length"))
	}
	jpeg = make([]byte, size)
	_, err = io.ReadFull(parts.R, jpeg)
	return header, jpeg, err
}

// cameraMessage is a frame as a WebSocket viewer gets it: the part's headers, an empty line and the JPEG.
func cameraMessage(header textproto.MIMEHeader, jpeg []byte) []byte {
	var message bytes.Buffer
	_ = http.Header(header).Write(&message)
	message.WriteString("\r\n")
	message.Write(jpeg)
	return message.Bytes()
}
