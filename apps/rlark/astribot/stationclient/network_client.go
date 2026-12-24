package stationclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

// ReadGatewayCredential reads what the Gateway shows Station API, as it is now: both sides read their file for each
// request, so it can be rotated.
func ReadGatewayCredential(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	credential := strings.TrimSpace(string(data))
	if len(credential) < 32 {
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
	if _, valid := HTTPSOrigin(address); !valid || credentialFile == "" {
		return nil, errors.New("Station API HTTPS origin and credential file are required")
	}
	client, err := NewHTTPClient(os.ReadFile, caFile, 12*time.Second)
	if err != nil {
		return nil, err
	}
	return &NetworkClient{endpoint: strings.TrimRight(address, "/") + "/v1/internal/node-network", credentialFile: credentialFile, http: client}, nil
}

// Read fetches one node’s network observation.
func (s *NetworkClient) Read(ctx context.Context, cluster, node string) (stationidentity.NodeNetworkSummary, error) {
	var result stationidentity.NodeNetworkSummary
	token, err := ReadGatewayCredential(s.credentialFile)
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
	err = json.NewDecoder(io.LimitReader(resp.Body, 16385)).Decode(&result)
	return result, err
}
