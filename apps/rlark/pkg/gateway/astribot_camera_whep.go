package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/util/validation"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

const (
	cameraWHEPLease = 14 * time.Second
	cameraSDPLimit  = 64 << 10
)

var whepLocationSegment = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

// cameraWHEP relays WHEP sessions to a dedicated MediaMTX: reader is its WHEP endpoint, control its API.
type cameraWHEP struct {
	reader, control cameraMediaEndpoint
	nodes           map[string]struct{}
	key             string
	client          *http.Client
	ready           atomic.Bool
	limiter         cameraStreamLimiter
	mu              sync.Mutex
	sessions        map[string]*cameraWHEPSession
}

type cameraMediaEndpoint struct {
	origin         *url.URL
	user, password string
}

type cameraWHEPSession struct {
	mu                         sync.Mutex
	owner, namespace, node     string
	agent, pod, view, upstream string
	expires                    time.Time
	closing                    bool
}

func newCameraWHEP() (*cameraWHEP, error) {
	origin := os.Getenv("RLARK_CAMERA_WHEP_ORIGIN")
	if origin == "" {
		return nil, nil
	}
	target, err := cameraMediaOrigin("RLARK_CAMERA_WHEP_ORIGIN")
	if err != nil {
		return nil, err
	}
	controlOrigin, err := cameraMediaOrigin("RLARK_CAMERA_WHEP_CONTROL_ORIGIN")
	if err != nil {
		return nil, err
	}
	nodes, err := cameraWHEPNodeAllowlist(os.Getenv("RLARK_CAMERA_WHEP_NODES"))
	if err != nil {
		return nil, err
	}
	credentials, err := cameraWHEPCredentials()
	if err != nil {
		return nil, err
	}
	if credentials.ReaderUser == "" || credentials.ReaderPassword == "" || len(credentials.SourceKey) < 32 {
		return nil, fmt.Errorf("camera WHEP requires reader credentials and a source key of at least 32 bytes")
	}
	if credentials.ControlUser == "" || credentials.ControlPassword == "" || credentials.ControlUser == credentials.ReaderUser {
		return nil, fmt.Errorf("camera WHEP requires separate MediaMTX control credentials")
	}
	return &cameraWHEP{
		reader:  cameraMediaEndpoint{origin: target, user: credentials.ReaderUser, password: credentials.ReaderPassword},
		control: cameraMediaEndpoint{origin: controlOrigin, user: credentials.ControlUser, password: credentials.ControlPassword},
		nodes:   nodes, key: credentials.SourceKey,
		client: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		sessions: make(map[string]*cameraWHEPSession),
	}, nil
}

type cameraWHEPCredentialFile struct {
	ReaderUser      string `json:"readerUser"`
	ReaderPassword  string `json:"readerPassword"`
	ControlUser     string `json:"controlUser"`
	ControlPassword string `json:"controlPassword"`
	SourceKey       string `json:"sourceKey"`
}

// cameraWHEPCredentials reads the file RLARK_CAMERA_CREDENTIAL_FILE names, which keeps the passwords out of the
// process environment.
func cameraWHEPCredentials() (cameraWHEPCredentialFile, error) {
	var credentials cameraWHEPCredentialFile
	data, err := os.ReadFile(os.Getenv("RLARK_CAMERA_CREDENTIAL_FILE"))
	if err != nil {
		return credentials, fmt.Errorf("read camera WHEP credential file: %w", err)
	}
	if err := json.Unmarshal(data, &credentials); err != nil {
		return credentials, fmt.Errorf("parse camera WHEP credential file: %w", err)
	}
	return credentials, nil
}

func cameraWHEPNodeAllowlist(value string) (map[string]struct{}, error) {
	if value == "" {
		return nil, fmt.Errorf("camera WHEP requires an explicit Kubernetes node allowlist")
	}
	nodes := make(map[string]struct{})
	for _, node := range strings.Split(value, ",") {
		node = strings.TrimSpace(node)
		if len(validation.IsDNS1123Subdomain(node)) > 0 {
			return nil, fmt.Errorf("camera WHEP node allowlist contains an invalid node name")
		}
		if _, exists := nodes[node]; exists {
			return nil, fmt.Errorf("camera WHEP node allowlist contains a duplicate node name")
		}
		nodes[node] = struct{}{}
	}
	return nodes, nil
}

func cameraMediaOrigin(variable string) (*url.URL, error) {
	target, err := url.Parse(os.Getenv(variable))
	if err != nil || (target.Scheme != "https" && target.Scheme != "http") ||
		target.Hostname() == "" || target.User != nil || (target.Path != "" && target.Path != "/") ||
		target.RawQuery != "" || target.Fragment != "" || target.ForceQuery {
		return nil, fmt.Errorf("%s must be a private HTTP(S) origin", variable)
	}
	return target, nil
}

// A single Gateway owns the dedicated MediaMTX instance.
// Keep WHEP unavailable until all previous readers have been disconnected.
func (m *cameraWHEP) reconcileStartup(ctx context.Context) {
	logger := log.FromContext(ctx)
	delay := time.NewTicker(5 * time.Second)
	defer delay.Stop()
	for ctx.Err() == nil {
		err := m.drainPreviousSessions(ctx)
		if err == nil {
			m.ready.Store(true)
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

func (m *cameraWHEP) request(ctx context.Context, endpoint cameraMediaEndpoint, method, path string, sdp []byte) (*http.Response, error) {
	target := *endpoint.origin
	target.Path = path
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(sdp))
	if err != nil {
		return nil, err
	}
	if method == http.MethodPost && sdp != nil {
		req.Header.Set("Content-Type", "application/sdp")
	}
	req.SetBasicAuth(endpoint.user, endpoint.password)
	return m.client.Do(req)
}

func (m *cameraWHEP) drainPreviousSessions(ctx context.Context) error {
	for range 4 {
		ids, err := m.previousSessions(ctx)
		if err != nil || len(ids) == 0 {
			return err
		}
		for _, id := range ids {
			response, err := m.request(ctx, m.control, http.MethodPost, "/v3/webrtc/sessions/kick/"+id.String(), nil)
			if err != nil {
				return fmt.Errorf("MediaMTX session removal request failed")
			}
			_ = response.Body.Close()
			if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusNoContent &&
				response.StatusCode != http.StatusNotFound {
				return fmt.Errorf("MediaMTX session removal returned HTTP %d", response.StatusCode)
			}
		}
	}
	return fmt.Errorf("MediaMTX still has sessions after reconciliation")
}

func (m *cameraWHEP) previousSessions(ctx context.Context) ([]uuid.UUID, error) {
	response, err := m.request(ctx, m.control, http.MethodGet, "/v3/webrtc/sessions/list", nil)
	if err != nil {
		return nil, fmt.Errorf("MediaMTX session listing request failed")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("MediaMTX session listing returned HTTP %d", response.StatusCode)
	}
	var page struct {
		ItemCount *int `json:"itemCount"`
		Items     []struct {
			ID uuid.UUID `json:"id"`
		} `json:"items"`
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&page)
	if err != nil || page.ItemCount == nil || *page.ItemCount < len(page.Items) ||
		(*page.ItemCount > 0 && len(page.Items) == 0) {
		return nil, fmt.Errorf("MediaMTX returned an invalid session listing")
	}
	ids := make([]uuid.UUID, 0, len(page.Items))
	for _, item := range page.Items {
		if item.ID == uuid.Nil {
			return nil, fmt.Errorf("MediaMTX returned a session without an ID")
		}
		ids = append(ids, item.ID)
	}
	return ids, nil
}

// MediaMTX returns a private session URL. Validate it against the stream
// requested by the Gateway and keep it private even on the same origin.
func cameraWHEPLocation(basePath, location string) bool {
	segment, ok := strings.CutPrefix(location, basePath+"/")
	return ok && whepLocationSegment.MatchString(segment)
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
	path := fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:%s/proxy/cameras/%s/h264-lease/%s",
		stations.RobotAddonNamespace, session.pod, stations.RobotCameraPort, session.view, id)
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

// postWHEPOffer posts the offer to MediaMTX until it creates the session or ctx ends: its 201, else nil and the
// status to answer.
func (m *cameraWHEP) postWHEPOffer(ctx context.Context, path string, offer []byte) (*http.Response, int) {
	for {
		result, err := m.request(ctx, m.reader, http.MethodPost, path, offer)
		if err != nil {
			return nil, http.StatusBadGateway
		}
		if result.StatusCode == http.StatusCreated {
			return result, 0
		}
		_ = result.Body.Close()
		if result.StatusCode != http.StatusNotFound {
			return nil, http.StatusBadGateway
		}
		select {
		case <-ctx.Done():
			return nil, http.StatusServiceUnavailable
		case <-time.After(250 * time.Millisecond):
		}
	}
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
	if session.closing || !time.Now().Before(session.expires) {
		c.Status(http.StatusGone)
		return
	}
	agent, pod, ok := g.cameraWHEPSource(c)
	if !ok {
		session.closing = true
		return
	}
	leaseContext, cancel := context.WithDeadline(c.Request.Context(), session.expires)
	defer cancel()
	if session.agent != agent || session.pod != pod || !g.changeCameraSource(leaseContext, http.MethodPut, c.Param("session"), session) {
		session.closing = true
		c.Status(http.StatusServiceUnavailable)
		return
	}
	if !time.Now().Before(session.expires) {
		session.closing = true
		c.Status(http.StatusGone)
		return
	}
	session.expires = time.Now().Add(cameraWHEPLease)
	c.Status(http.StatusNoContent)
}

func (g *Gateway) reapCameraWHEP(id string, session *cameraWHEPSession) {
	m := g.cameraMedia
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	sourceReleased := false
	for range tick.C {
		session.mu.Lock()
		session.closing = session.closing || !time.Now().Before(session.expires)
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
