package stationops

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

// readObject reads the station's cluster with the client the station was verified by (a stations.ObjectReader).
func (s Station) readObject(ctx context.Context, path string, object any) (status int, err error) {
	raw, err := s.Client.CoreV1().RESTClient().Get().RequestURI(path).Do(ctx).StatusCode(&status).Raw()
	if err != nil {
		return status, err
	}
	return status, json.Unmarshal(raw, object)
}

func (h ReadRoutes) body(w http.ResponseWriter, r *http.Request) {
	h.media(w, r, stations.BodySnapshotPath, false, func(station Station, stream io.Reader) {
		snapshot, ok := stations.ReadBodySnapshot(stream, station.NodeUID)
		if !ok {
			http.Error(w, "body observation does not match this node", http.StatusBadGateway)
			return
		}
		httpjson.Write(w, http.StatusOK, map[string]any{"state": "available", "snapshot": snapshot})
	})
}

func (h ReadRoutes) camera(w http.ResponseWriter, r *http.Request) {
	path, ok := stations.RobotCameraPath(r.PathValue("view"), false)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h.media(w, r, path, false, func(_ Station, stream io.Reader) {
		raw, err := io.ReadAll(io.LimitReader(stream, (8<<20)+1))
		if err != nil || len(raw) > 8<<20 {
			http.Error(w, "camera reply unavailable", http.StatusBadGateway)
			return
		}
		contentType := "image/jpeg"
		if r.PathValue("view") == "" {
			contentType = "application/json"
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(raw)
	})
}

func (h ReadRoutes) cameraStream(w http.ResponseWriter, r *http.Request) {
	path, ok := stations.RobotCameraPath(r.PathValue("view"), true)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h.media(w, r, path, true, func(_ Station, stream io.Reader) {
		if err := relayCameraFrames(w, stream); err != nil {
			http.Error(w, "camera did not provide a JPEG stream", http.StatusBadGateway)
		}
	})
}

// relayCameraFrames relays the JPEG parts of the S1U camera protocol. It returns an error only when not one frame was
// sent; after that a broken source or viewer just ends the stream.
func relayCameraFrames(w http.ResponseWriter, stream io.Reader) error {
	parts := textproto.NewReader(bufio.NewReader(io.LimitReader(stream, 64<<20)))
	writer := multipart.NewWriter(w)
	for sent := false; ; sent = true {
		frame, err := nextCameraFrame(parts, 2<<20)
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

// nextCameraFrame reads one part, of at most limit bytes, of the camera service's multipart stream by its
// Content-Length, without waiting for the boundary after it, which comes only with the next frame.
func nextCameraFrame(parts *textproto.Reader, limit int) ([]byte, error) {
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
	if err != nil || size <= 0 || size > limit {
		return nil, fmt.Errorf("camera frame of Content-Length %q", header.Get("Content-Length"))
	}
	jpeg := make([]byte, size)
	_, err = io.ReadFull(parts.R, jpeg)
	return jpeg, err
}

// media has serve answer with what the robot's camera service answers at path. A connection is bounded, a stream's
// too: opening the next one checks the session and the Node's identity again.
func (h ReadRoutes) media(w http.ResponseWriter, r *http.Request, path string, streaming bool, serve func(Station, io.Reader)) {
	timeout := 5 * time.Second
	if streaming {
		timeout = 12 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	station, stream, err := h.openMedia(r.WithContext(ctx), path, streaming)
	if err != nil {
		respondLookup(w, err)
		return
	}
	defer stream.Close()
	serve(station, stream)
}

func (h ReadRoutes) openMedia(r *http.Request, path string, streaming bool) (Station, io.ReadCloser, error) {
	ctx := r.Context()
	station, err := h.lookup(r)
	if err != nil {
		return Station{}, nil, err
	}
	pod, err := stations.InstalledRobotAddonPod(ctx, station.readObject, station.Name)
	if err != nil {
		return Station{}, nil, err
	}
	if pod == "" {
		return Station{}, nil, errors.New("robot add-on is unavailable")
	}
	// The member credential only needs get on pods/proxy in the designated
	// Addon namespace. The caller cannot supply any part of this proxy path.
	request := station.Client.CoreV1().RESTClient().Get().AbsPath(stations.RobotCameraAddress(pod, path))
	if streaming {
		request.Param("fps", "3")
	}
	stream, err := request.Stream(ctx)
	return station, stream, err
}
