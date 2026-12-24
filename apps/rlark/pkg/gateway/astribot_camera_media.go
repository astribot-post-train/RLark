package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/mediamtx"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// cameraWHEP relays WHEP sessions to a dedicated MediaMTX.
type cameraWHEP struct {
	media    mediamtx.Client
	nodes    map[string]struct{}
	key      string
	ready    atomic.Bool
	limiter  cameraStreamLimiter
	mu       sync.Mutex
	sessions map[string]*cameraWHEPSession
}

func newCameraWHEP() (*cameraWHEP, error) {
	if os.Getenv("RLARK_CAMERA_WHEP_ORIGIN") == "" {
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
		media: mediamtx.Client{
			Reader:  mediamtx.Endpoint{Origin: target, User: credentials.ReaderUser, Password: credentials.ReaderPassword},
			Control: mediamtx.Endpoint{Origin: controlOrigin, User: credentials.ControlUser, Password: credentials.ControlPassword},
			HTTP: &http.Client{
				Timeout:       5 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			},
		},
		nodes: nodes, key: credentials.SourceKey,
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
	invalid := fmt.Errorf("%s must be a private HTTP(S) origin", variable)
	target, err := url.Parse(os.Getenv(variable))
	if err != nil || target.Hostname() == "" || target.Scheme != "https" && target.Scheme != "http" {
		return nil, invalid
	}
	// An origin has no user, path, query or fragment beside it.
	origin := url.URL{Scheme: target.Scheme, Host: target.Host}
	if strings.TrimSuffix(target.String(), "/") != origin.String() {
		return nil, invalid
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
		err := m.media.DrainSessions(ctx)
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
