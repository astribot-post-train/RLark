package stationidentity

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// httpsOrigin parses address and says whether it is https://host[:port] and nothing more.
func httpsOrigin(address string) (origin *url.URL, valid bool) {
	origin, err := url.Parse(address)
	return origin, err == nil && origin.Host != "" && strings.TrimSuffix(address, "/") == "https://"+origin.Host
}

// newStationHTTPClient reaches Station API verified by the CA of caFile (read with read), and follows no redirect:
// a redirect would carry the caller's credential elsewhere.
func newStationHTTPClient(read func(string) ([]byte, error), caFile string, timeout time.Duration) (*http.Client, error) {
	pem, err := read(caFile)
	if err != nil {
		return nil, errors.New("read Station API CA")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("invalid Station API CA")
	}
	return &http.Client{Timeout: timeout, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("Station API redirects are not allowed") }}, nil
}

// readGatewayCredential reads what the Gateway shows Station API, as it is now: both sides read their file for each
// request, so it can be rotated.
func readGatewayCredential(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	credential := strings.TrimSpace(string(data))
	if len(credential) < 32 || len(credential) > 4096 || strings.ContainsAny(credential, " \t\r\n") {
		return "", errors.New("invalid Station credential")
	}
	return credential, nil
}

// NetworkClient reads node network observations from Station API.
type NetworkClient struct {
	endpoint, credentialFile string
	http                     *http.Client
}

// ErrNetworkCredentialRejected indicates that Station API rejected the credential.
var ErrNetworkCredentialRejected = errors.New("Station network service credential rejected")

// NewNetworkClient creates a Station API client that rereads its credential for each request.
func NewNetworkClient(address, caFile, credentialFile string) (*NetworkClient, error) {
	if _, valid := httpsOrigin(address); !valid || credentialFile == "" {
		return nil, errors.New("Station API HTTPS origin and credential file are required")
	}
	client, err := newStationHTTPClient(os.ReadFile, caFile, 12*time.Second)
	if err != nil {
		return nil, err
	}
	return &NetworkClient{endpoint: strings.TrimRight(address, "/") + "/v1/internal/node-network", credentialFile: credentialFile, http: client}, nil
}

// Read fetches one node’s network observation.
func (s *NetworkClient) Read(ctx context.Context, cluster, node string) (NodeNetworkSummary, error) {
	var result NodeNetworkSummary
	token, err := readGatewayCredential(s.credentialFile)
	if err != nil {
		return result, err
	}
	body, _ := json.Marshal(map[string]string{"cluster_id": cluster, "node_name": node})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return result, ErrNetworkCredentialRejected
	}
	if resp.StatusCode != http.StatusOK {
		return result, errors.New("Station network query failed")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16385)).Decode(&result); err != nil {
		return result, err
	}
	if result.State != "current" && result.State != "stale" && result.State != "unreported" {
		return result, errors.New("invalid Station network response")
	}
	return result, nil
}
