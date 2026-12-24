// Package camerarelay bounds the camera streams the Gateway relays and relays WHEP sessions on robots' cameras to a
// dedicated MediaMTX, which the robots publish to for as long as a session's lease is renewed.
package camerarelay

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/rlinf/rlark/apps/rlark/astribot/mediamtx"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

const (
	sessionLease       = 14 * time.Second
	maxSessions        = 20
	maxSessionsOfOwner = 4
)

// Proxy sends a request to a path of the cluster's API server.
type Proxy func(
	ctx context.Context, client *http.Client, method, agentID, path string, body []byte, headers map[string]string,
) (*http.Response, error)

type Relay struct {
	media    mediamtx.Client
	robots   *http.Client
	proxy    Proxy
	nodes    map[string]struct{}
	key      string
	ready    atomic.Bool
	limiter  Limiter
	mu       sync.Mutex
	sessions map[string]*Session
}

// Camera is a view of a robot node's cameras and who watches it.
type Camera struct{ Owner, Namespace, Node, View string }

// Source is what serves a camera now: the robot's Addon Pod in its cluster.
type Source struct{ Agent, Pod string }

// Session is one viewer's session on a camera, as long as its lease lasts.
type Session struct {
	relay    *Relay
	id       string
	camera   Camera
	source   Source
	upstream string

	mu      sync.Mutex
	expires time.Time
	closing bool
}

// Reconcile makes the relay ready once every reader of an earlier Gateway is disconnected: a single Gateway owns the
// MediaMTX.
func (r *Relay) Reconcile(ctx context.Context) {
	logger := log.FromContext(ctx)
	delay := time.NewTicker(5 * time.Second)
	defer delay.Stop()
	for ctx.Err() == nil {
		err := r.media.DrainSessions(ctx)
		if err == nil {
			r.ready.Store(true)
			return
		}
		logger.Error(err, "Camera WHEP is waiting for MediaMTX session reconciliation")
		select {
		case <-ctx.Done():
			return
		case <-delay.C:
		}
	}
}

func (r *Relay) Ready() bool { return r.ready.Load() }

// Serves says whether the node is one of the allowlist.
func (r *Relay) Serves(node string) bool {
	_, allowed := r.nodes[node]
	return allowed
}

// Open makes a session of the viewer's offer and answers its ID and SDP answer, with the HTTP status that says how it
// went: 201 for a session.
func (r *Relay) Open(ctx context.Context, camera Camera, source Source, offer []byte) (id string, answer []byte, status int) {
	if !r.limiter.Acquire(camera.Owner, maxSessions, maxSessionsOfOwner) {
		return "", nil, http.StatusTooManyRequests
	}
	session := &Session{relay: r, id: uuid.NewString(), camera: camera, source: source}
	created, status := session.connect(ctx, offer)
	if created == nil {
		// The robot may have been asked for its stream even when its answer did not arrive.
		session.askSource(context.WithoutCancel(ctx), http.MethodDelete)
		r.limiter.Release(camera.Owner)
		return "", nil, status
	}
	// From here on the reaper ends the session: at its lease, or at once without an answer to give.
	session.upstream, session.closing = created.Location, created.Answer == nil
	session.expires = time.Now().Add(sessionLease)
	r.mu.Lock()
	r.sessions[session.id] = session
	r.mu.Unlock()
	go session.reap()
	if created.Answer == nil {
		return "", nil, http.StatusBadGateway
	}
	return session.id, created.Answer, http.StatusCreated
}

// SessionOf is the session of the ID when it is this viewer's on this camera, else nil.
func (r *Relay) SessionOf(id string, camera Camera) *Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	if session := r.sessions[id]; session != nil && session.camera == camera {
		return session
	}
	return nil
}

// connect has the robot publish its camera and MediaMTX create the session on it; else nil and the status to answer.
func (s *Session) connect(ctx context.Context, offer []byte) (*mediamtx.Session, int) {
	if !s.askSource(ctx, http.MethodPut) {
		return nil, http.StatusServiceUnavailable
	}
	// The lease starts the publisher asynchronously: a stream still missing may become ready during the initial GOP.
	connect, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.relay.media.Offer(connect, s.streamPath(), offer)
}

// askSource has the robot publish its camera for the session (PUT) or stop (DELETE), and says whether it does.
func (s *Session) askSource(ctx context.Context, method string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	path := stations.RobotCameraAddress(s.source.Pod, "/cameras/"+s.camera.View+"/h264-lease/"+s.id)
	response, err := s.relay.proxy(ctx, s.relay.robots, method, s.source.Agent, path, nil, map[string]string{
		"X-RLark-Camera-Source-Key":  s.relay.key,
		"X-RLark-Camera-Source-Path": s.streamPath(),
	})
	if err != nil {
		return false
	}
	_ = response.Body.Close()
	return response.StatusCode == http.StatusNoContent
}

func (s *Session) streamPath() string {
	return "/" + s.source.Agent + "/" + s.camera.Node + "/" + s.camera.View
}

func (s *Session) expired() bool { return !time.Now().Before(s.expires) }

// Close leaves the session to the reaper.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closing = true
}

// Renew extends the lease while the source is still the session's, and closes the session when it cannot be. It answers
// the HTTP status that says how it went (204 when renewed), 0 when current, which finds the source, has answered.
func (s *Session) Renew(ctx context.Context, current func() (Source, bool)) (status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.expired() {
		return http.StatusGone
	}
	s.closing = true
	source, ok := current()
	if !ok {
		return 0
	}
	ctx, cancel := context.WithDeadline(ctx, s.expires)
	defer cancel()
	switch {
	case s.source != source || !s.askSource(ctx, http.MethodPut):
		return http.StatusServiceUnavailable
	case s.expired():
		return http.StatusGone
	}
	s.closing, s.expires = false, time.Now().Add(sessionLease)
	return http.StatusNoContent
}

// reap waits for the session to close and ends it at the robot and at MediaMTX; until MediaMTX has, it counts against
// its viewer's limit.
func (s *Session) reap() {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	sourceReleased := false
	for range tick.C {
		s.mu.Lock()
		s.closing = s.closing || s.expired()
		closing := s.closing
		s.mu.Unlock()
		if !closing {
			continue
		}
		if !sourceReleased {
			sourceReleased = s.askSource(context.Background(), http.MethodDelete)
		}
		if s.relay.media.End(context.Background(), s.upstream) {
			s.relay.mu.Lock()
			delete(s.relay.sessions, s.id)
			s.relay.mu.Unlock()
			s.relay.limiter.Release(s.camera.Owner)
			return
		}
	}
}
