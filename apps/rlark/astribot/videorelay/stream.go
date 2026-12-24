package videorelay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	rlarklog "github.com/rlinf/rlark/apps/rlark/pkg/log"
)

const (
	linger       = 10 * time.Second // a stream outlives its last viewer by this
	firstFrameIn = 10 * time.Second
	nextFrameIn  = 5 * time.Second
	robotPort    = "18892"
)

var errUnwatched = errors.New("nobody watches")

// stream is one view of one robot in one quality, read from its source once however many watch. Its fields are the
// relay's, under the relay's lock.
type stream struct {
	header    []byte
	sinceKey  []frame // what a new viewer needs to have a picture at once
	viewers   map[*viewer]struct{}
	unwatched *time.Timer
}

// watch sends the stream of this name (address/view/quality) to a connection until the connection ends.
func (r *relay) watch(c *connection, name string, limit *budget) {
	v := newViewer(c.end)
	s := r.join(name, v)
	go v.send(c, limit)
	<-c.ctx.Done()
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(s.viewers, v)
	if len(s.viewers) == 0 {
		s.unwatched.Reset(linger)
	}
}

func (r *relay) join(name string, v *viewer) *stream {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.streams[name]
	if s == nil {
		ctx, stop := context.WithCancelCause(context.Background())
		s = &stream{viewers: map[*viewer]struct{}{}}
		s.unwatched = time.AfterFunc(linger, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if len(s.viewers) == 0 {
				r.forget(name, s)
				stop(errUnwatched)
			}
		})
		r.streams[name] = s
		go r.read(ctx, stop, name, s)
	}
	s.unwatched.Stop()
	s.viewers[v] = struct{}{}
	if s.header != nil {
		v.pushHeader(s.header)
	}
	for _, f := range s.sinceKey {
		v.push(f.data, f.key)
	}
	return s
}

// forget lets the next viewer start the stream anew; a stream that already took this one's place stays.
func (r *relay) forget(name string, s *stream) {
	if r.streams[name] == s {
		delete(r.streams, name)
	}
}

// read passes the source on to whoever watches, until it ends, falls silent or is stopped.
func (r *relay) read(ctx context.Context, stop context.CancelCauseFunc, name string, s *stream) {
	log := rlarklog.GetLogger().WithName("video-relay").WithValues("stream", name)
	log.Info("stream opened")
	silent := time.AfterFunc(firstFrameIn, func() { stop(noPicture("相机没有画面")) })
	source, err := r.open(ctx, name)
	if err == nil {
		err = readMP4(source, func(header []byte) {
			r.mu.Lock()
			defer r.mu.Unlock()
			s.header = header
			for v := range s.viewers {
				v.pushHeader(header)
			}
		}, func(data []byte, key bool) {
			silent.Reset(nextFrameIn)
			r.mu.Lock()
			defer r.mu.Unlock()
			if key {
				s.sinceKey = nil
			}
			s.sinceKey = append(s.sinceKey, frame{key: key, data: data})
			for v := range s.viewers {
				v.push(data, key)
			}
		})
		source.Close()
	}
	silent.Stop()
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	stop(err)
	log.Info("stream ended", "reason", err.Error())

	// Only what a source said for people is passed on: any other error may hold an address inside the network.
	var why *websocket.CloseError
	if !errors.As(err, &why) || why.Code != codeNoPicture {
		why = noPicture("相机画面断了")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forget(name, s)
	for v := range s.viewers {
		v.end(why)
	}
}

// open is the source of a stream: the relay above this one, or the robot itself.
func (r *relay) open(ctx context.Context, name string) (io.ReadCloser, error) {
	if r.Upstream != "" {
		dialer := websocket.Dialer{NetDialContext: r.transport.DialContext}
		conn, _, err := dialer.DialContext(ctx, r.Upstream+"/stream/"+name, nil)
		if err != nil {
			return nil, err
		}
		context.AfterFunc(ctx, func() { conn.Close() })
		return &messageReader{Conn: conn}, nil
	}
	address, viewAndQuality, _ := strings.Cut(name, "/")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+":"+robotPort+"/"+viewAndQuality, nil)
	if err != nil {
		return nil, err
	}
	answer, err := r.transport.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	if answer.StatusCode != http.StatusOK {
		defer answer.Body.Close()
		return nil, noPicture(said(answer))
	}
	return answer.Body, nil
}

// messageReader reads the messages of the relay above as one MP4, and answers each as every viewer does.
type messageReader struct {
	*websocket.Conn
	rest []byte
}

func (m *messageReader) Read(p []byte) (int, error) {
	for len(m.rest) == 0 {
		_, message, err := m.ReadMessage()
		if err != nil {
			return 0, err
		}
		if err := m.WriteMessage(websocket.BinaryMessage, nil); err != nil {
			return 0, err
		}
		m.rest = message
	}
	n := copy(p, m.rest)
	m.rest = m.rest[n:]
	return n, nil
}
