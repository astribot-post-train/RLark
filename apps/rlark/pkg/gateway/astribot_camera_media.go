package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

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

var whepLocationSegment = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

// MediaMTX returns a private session URL. Validate it against the stream
// requested by the Gateway and keep it private even on the same origin.
func cameraWHEPLocation(basePath, location string) bool {
	segment, ok := strings.CutPrefix(location, basePath+"/")
	return ok && whepLocationSegment.MatchString(segment)
}
