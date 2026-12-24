package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
)

// networkTelemetryClient connects with the node's telemetry certificate, which must name the configured source.
func (c Config) networkTelemetryClient(options networkTelemetryConfig) (*http.Client, error) {
	certificate, err := tls.LoadX509KeyPair(options.Certificate, options.Key)
	if err != nil {
		return nil, fmt.Errorf("load independent network telemetry key pair: %w", err)
	}
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("read network telemetry leaf certificate: %w", err)
	}
	meta, _ := cert.GetX509CertMeta(leaf)
	certified := observability.NodeRef{
		ClusterID: meta[observability.CertMetaCluster], Name: meta[observability.CertMetaNode], UID: meta[observability.CertMetaNodeUID],
	}
	if meta[apis.MetaCertRole] != observability.CertificateRole || certified != options.Source {
		return nil, fmt.Errorf("network telemetry certificate must match the configured source instance")
	}
	tlsConfig := &tls.Config{
		Certificates: []tls.Certificate{certificate},
		ServerName:   c.ClientConfig.ServerHostname, MinVersion: tls.VersionTLS12,
	}
	if c.ClientConfig.CAPath != "" {
		pem, err := os.ReadFile(c.ClientConfig.CAPath)
		if err != nil {
			return nil, fmt.Errorf("read telemetry server trust roots: %w", err)
		}
		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("telemetry server trust roots contain no certificate")
		}
	}
	return &http.Client{
		Timeout:       3 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: tlsConfig, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// send posts one batch and returns how long to wait before the next when the server asks for it.
func (t *networkTelemetry) send(ctx context.Context, batch observability.Batch) (time.Duration, error) {
	body, err := json.Marshal(batch)
	if err != nil {
		return 0, fmt.Errorf("encode telemetry: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("build telemetry request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := t.client.Do(request)
	if err != nil {
		return 0, fmt.Errorf("send network telemetry: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusNoContent:
		return 0, nil
	case http.StatusOK:
		var receipt observability.BatchReceipt
		if err := json.NewDecoder(io.LimitReader(response.Body, 32<<10)).Decode(&receipt); err != nil {
			return 0, fmt.Errorf("decode telemetry receipt: %w", err)
		}
		return 0, fmt.Errorf("%w: %d destinations' windows (%s)", observability.ErrBatchRejected,
			len(receipt.RejectedWindows), observability.DestinationUnregistered)
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestEntityTooLarge:
		return 0, fmt.Errorf("%w: HTTP %d", observability.ErrBatchRejected, response.StatusCode)
	default:
		seconds, _ := strconv.Atoi(response.Header.Get("Retry-After"))
		return time.Duration(min(max(seconds, 0), 60)) * time.Second,
			fmt.Errorf("network telemetry rejected: HTTP %d", response.StatusCode)
	}
}
