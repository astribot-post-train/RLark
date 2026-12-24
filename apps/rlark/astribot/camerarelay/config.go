package camerarelay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/mediamtx"
)

// New is the relay the environment configures, nil without one. It reaches the robots through proxy, over transport.
func New(transport http.RoundTripper, proxy Proxy) (*Relay, error) {
	if os.Getenv("RLARK_CAMERA_WHEP_ORIGIN") == "" {
		return nil, nil
	}
	target, err := originOf("RLARK_CAMERA_WHEP_ORIGIN")
	if err != nil {
		return nil, err
	}
	controlOrigin, err := originOf("RLARK_CAMERA_WHEP_CONTROL_ORIGIN")
	if err != nil {
		return nil, err
	}
	nodes, err := nodeAllowlist(os.Getenv("RLARK_CAMERA_WHEP_NODES"))
	if err != nil {
		return nil, err
	}
	credentials, err := readCredentials()
	if err != nil {
		return nil, err
	}
	if credentials.ReaderUser == "" || credentials.ReaderPassword == "" || len(credentials.SourceKey) < 32 {
		return nil, fmt.Errorf("camera WHEP requires reader credentials and a source key of at least 32 bytes")
	}
	if credentials.ControlUser == "" || credentials.ControlPassword == "" || credentials.ControlUser == credentials.ReaderUser {
		return nil, fmt.Errorf("camera WHEP requires separate MediaMTX control credentials")
	}
	return &Relay{
		media: mediamtx.Client{
			Reader:  mediamtx.Endpoint{Origin: target, User: credentials.ReaderUser, Password: credentials.ReaderPassword},
			Control: mediamtx.Endpoint{Origin: controlOrigin, User: credentials.ControlUser, Password: credentials.ControlPassword},
			HTTP:    &http.Client{Timeout: 5 * time.Second, CheckRedirect: noRedirect},
		},
		robots: &http.Client{Transport: transport, CheckRedirect: noRedirect}, proxy: proxy,
		nodes: nodes, key: credentials.SourceKey, sessions: make(map[string]*Session),
	}, nil
}

// noRedirect answers a redirect as it is: what the relay sends is for one host alone.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type credentialFile struct {
	ReaderUser      string `json:"readerUser"`
	ReaderPassword  string `json:"readerPassword"`
	ControlUser     string `json:"controlUser"`
	ControlPassword string `json:"controlPassword"`
	SourceKey       string `json:"sourceKey"`
}

// readCredentials reads the file RLARK_CAMERA_CREDENTIAL_FILE names, which keeps the passwords out of the
// process environment.
func readCredentials() (credentialFile, error) {
	var credentials credentialFile
	data, err := os.ReadFile(os.Getenv("RLARK_CAMERA_CREDENTIAL_FILE"))
	if err != nil {
		return credentials, fmt.Errorf("read camera WHEP credential file: %w", err)
	}
	if err := json.Unmarshal(data, &credentials); err != nil {
		return credentials, fmt.Errorf("parse camera WHEP credential file: %w", err)
	}
	return credentials, nil
}

func nodeAllowlist(value string) (map[string]struct{}, error) {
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

func originOf(variable string) (*url.URL, error) {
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
