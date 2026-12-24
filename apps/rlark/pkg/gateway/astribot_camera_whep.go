package gateway

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/util/validation"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

const (
	cameraWHEPLease = 14 * time.Second
	cameraSDPLimit  = 64 << 10
)

type cameraWHEPSession struct {
	mu                         sync.Mutex
	owner, namespace, node     string
	agent, pod, view, upstream string
	expires                    time.Time
	closing                    bool
}

func (g *Gateway) cameraWHEPSource(c *gin.Context) (string, string, bool) {
	namespace := c.Query("namespace")
	if len(validation.IsDNS1123Subdomain(c.Param("name"))) > 0 ||
		len(validation.IsDNS1123Label(namespace)) > 0 || !stations.IsRobotCameraView(c.Param("camera")) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid node, namespace or camera view")
		return "", "", false
	}
	if _, allowed := g.cameraMedia.nodes[c.Param("name")]; !allowed {
		c.Status(http.StatusNotFound)
		return "", "", false
	}
	clusters, err := g.registeredClusters(c.Request.Context())
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Cluster API request failed")
		return "", "", false
	}
	if !slices.ContainsFunc(clusters, func(cluster rlarkv1alpha1.Cluster) bool { return cluster.Spec.AgentNamespace == namespace }) {
		respondError(c, http.StatusConflict, CodeInvalidRequest, "camera namespace is not a Cluster's")
		return "", "", false
	}
	return g.stationCameraRoutes().RunningRobotAddon(c)
}

func (g *Gateway) changeCameraSource(ctx context.Context, method, id string, session *cameraWHEPSession) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	path := stations.RobotCameraAddress(session.pod, "/cameras/"+session.view+"/h264-lease/"+id)
	client := &http.Client{
		Transport:     g.serverTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := g.proxyKubeRequestUsing(ctx, client, method, session.agent, path, nil, map[string]string{
		"X-RLark-Camera-Source-Key":  g.cameraMedia.key,
		"X-RLark-Camera-Source-Path": session.streamPath(),
	})
	if err != nil {
		return false
	}
	_ = response.Body.Close()
	return response.StatusCode == http.StatusNoContent
}

func (s *cameraWHEPSession) expired() bool { return !time.Now().Before(s.expires) }

func (s *cameraWHEPSession) streamPath() string {
	return "/" + s.agent + "/" + s.node + "/" + s.view
}

func cameraWHEPOwner(c *gin.Context) string {
	return c.GetString(authSubjectKey) + "\x00" + cameraStreamOwner(c)
}

// cameraWHEPRequest reads a WHEP offer for a camera of a robot node and the session it asks for. On failure it has
// answered.
func (g *Gateway) cameraWHEPRequest(c *gin.Context) (*cameraWHEPSession, []byte, bool) {
	if g.cameraMedia == nil {
		c.Status(http.StatusNotFound)
		return nil, nil, false
	}
	if !g.cameraMedia.ready.Load() {
		c.Status(http.StatusServiceUnavailable)
		return nil, nil, false
	}
	contentType, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type"))
	offer, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, cameraSDPLimit))
	if err != nil || contentType != "application/sdp" || len(offer) == 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "a bounded SDP offer is required")
		return nil, nil, false
	}
	agent, pod, ok := g.cameraWHEPSource(c)
	session := &cameraWHEPSession{
		owner:     cameraWHEPOwner(c),
		namespace: c.Query("namespace"), node: c.Param("name"), view: c.Param("camera"),
		agent: agent, pod: pod,
	}
	return session, offer, ok
}

func (g *Gateway) openCameraWHEP(c *gin.Context) {
	session, offer, ok := g.cameraWHEPRequest(c)
	if !ok {
		return
	}
	m, owner := g.cameraMedia, session.owner
	if !m.limiter.acquire(owner, 20, 4) {
		c.Status(http.StatusTooManyRequests)
		return
	}
	id := uuid.NewString()
	handedOver := false
	defer func() {
		if !handedOver {
			// The PUT may have reached the robot even when its response did not.
			g.changeCameraSource(context.WithoutCancel(c.Request.Context()), http.MethodDelete, id, session)
			m.limiter.release(owner)
		}
	}()
	ctx := c.Request.Context()
	if !g.changeCameraSource(ctx, http.MethodPut, id, session) {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	// The lease starts the publisher asynchronously: a stream still missing may become ready during the initial GOP.
	connect, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path := session.streamPath() + "/whep"
	result, status := m.postWHEPOffer(connect, path, offer)
	if result == nil {
		c.Status(status)
		return
	}
	defer func() { _ = result.Body.Close() }()
	session.upstream = result.Header.Get("Location")
	if !cameraWHEPLocation(path, session.upstream) {
		c.Status(http.StatusBadGateway)
		return
	}
	handedOver = true
	answer, ok := g.keepCameraWHEP(id, session, result)
	if !ok {
		c.Status(http.StatusBadGateway)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Location", c.Request.URL.Path+"/"+id+"?"+url.Values{"namespace": {session.namespace}}.Encode())
	c.Data(http.StatusCreated, "application/sdp", answer)
}

// keepCameraWHEP keeps the session MediaMTX created for its lease, under its reaper, and reads MediaMTX's SDP answer.
// On a bad answer the session is marked closing, so the reaper ends it.
func (g *Gateway) keepCameraWHEP(id string, session *cameraWHEPSession, result *http.Response) ([]byte, bool) {
	m := g.cameraMedia
	session.expires = time.Now().Add(cameraWHEPLease)
	m.mu.Lock()
	m.sessions[id] = session
	m.mu.Unlock()
	go g.reapCameraWHEP(id, session)
	answer, err := io.ReadAll(io.LimitReader(result.Body, cameraSDPLimit+1))
	answerType, _, _ := mime.ParseMediaType(result.Header.Get("Content-Type"))
	if err != nil || answerType != "application/sdp" || len(answer) == 0 || len(answer) > cameraSDPLimit {
		session.mu.Lock()
		session.closing = true
		session.mu.Unlock()
		return nil, false
	}
	return answer, true
}

func (g *Gateway) updateCameraWHEP(c *gin.Context) {
	m := g.cameraMedia
	if m == nil {
		c.Status(http.StatusNotFound)
		return
	}
	m.mu.Lock()
	session := m.sessions[c.Param("session")]
	m.mu.Unlock()
	if session == nil || session.owner != cameraWHEPOwner(c) || session.namespace != c.Query("namespace") ||
		session.node != c.Param("name") || session.view != c.Param("camera") {
		c.Status(http.StatusNotFound)
		return
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if c.Request.Method == http.MethodDelete {
		session.closing = true
		c.Status(http.StatusAccepted)
		return
	}
	if session.closing || session.expired() {
		c.Status(http.StatusGone)
		return
	}
	session.closing = !g.renewCameraWHEP(c, session)
}

// renewCameraWHEP extends the lease of a session whose robot still serves the same source, and answers either way.
func (g *Gateway) renewCameraWHEP(c *gin.Context, session *cameraWHEPSession) bool {
	agent, pod, ok := g.cameraWHEPSource(c)
	if !ok {
		return false
	}
	lease, cancel := context.WithDeadline(c.Request.Context(), session.expires)
	defer cancel()
	if session.agent != agent || session.pod != pod || !g.changeCameraSource(lease, http.MethodPut, c.Param("session"), session) {
		c.Status(http.StatusServiceUnavailable)
		return false
	}
	if session.expired() {
		c.Status(http.StatusGone)
		return false
	}
	session.expires = time.Now().Add(cameraWHEPLease)
	c.Status(http.StatusNoContent)
	return true
}

func (g *Gateway) reapCameraWHEP(id string, session *cameraWHEPSession) {
	m := g.cameraMedia
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	sourceReleased := false
	for range tick.C {
		session.mu.Lock()
		session.closing = session.closing || session.expired()
		closing := session.closing
		session.mu.Unlock()
		if !closing {
			continue
		}
		if !sourceReleased {
			sourceReleased = g.changeCameraSource(context.Background(), http.MethodDelete, id, session)
		}
		result, err := m.request(context.Background(), m.reader, http.MethodDelete, session.upstream, nil)
		if err != nil {
			continue
		}
		_ = result.Body.Close()
		switch result.StatusCode {
		case http.StatusOK, http.StatusNoContent, http.StatusNotFound, http.StatusGone:
			m.mu.Lock()
			delete(m.sessions, id)
			m.mu.Unlock()
			m.limiter.release(session.owner)
			return
		}
	}
}
