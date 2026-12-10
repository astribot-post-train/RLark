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
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
)

type telemetryDestination struct {
	Namespace string                  `json:"agentNamespace"`
	Node      observability.NodeRef   `json:"node"`
	Transport observability.Transport `json:"transport"`
	Probe     *telemetryProbe         `json:"probe,omitempty"`
	ProbeOnly bool                    `json:"probeOnly,omitempty"`
}

type telemetryProbe struct {
	Domain string `json:"domain"`
	Pod    string `json:"pod"`
}

type networkTelemetry struct {
	collector *observability.BusinessCollector
	probes    map[observability.Route]telemetryProbe
	send      func(context.Context, observability.Batch) (time.Duration, error)
}

type networkTelemetryConfig struct {
	Source       observability.NodeRef  `json:"source"`
	Certificate  string                 `json:"certificate"`
	Key          string                 `json:"key"`
	Destinations []telemetryDestination `json:"destinations"`
}

func (c Config) buildNetworkTelemetry() (*networkTelemetry, error) {
	options, err := readNetworkTelemetry(c.NetworkTelemetryConfig)
	if err != nil {
		return nil, err
	}
	if !options.Source.Valid() || options.Source.Name != c.NodeName {
		return nil, fmt.Errorf("telemetry source must match the local node")
	}
	routes := make(map[observability.Route]observability.NodeRef, len(options.Destinations))
	destinations := make(map[observability.NodeRef]struct{})
	probes := make(map[observability.Route]telemetryProbe)
	probeOnly := make([]observability.Route, 0)
	for _, target := range options.Destinations {
		if !target.Node.Valid() || target.Node == options.Source || len(validation.IsDNS1123Label(target.Namespace)) != 0 {
			return nil, fmt.Errorf("invalid telemetry destination")
		}
		route := observability.Route{Namespace: target.Namespace, Node: target.Node.Name, Transport: target.Transport}
		switch target.Transport {
		case observability.DirectTCP:
			if target.Namespace != c.ClientConfig.ServerNamespace || target.Node.ClusterID != options.Source.ClusterID || !c.EnableSameClusterDirect {
				return nil, fmt.Errorf("direct telemetry requires an enabled local route")
			}
			route.ID = "direct"
		case observability.SSHRelay:
			if c.RLarkServerSSHAddress == "" ||
				(target.Namespace == c.ClientConfig.ServerNamespace && c.EnableSameClusterDirect) {
				return nil, fmt.Errorf("invalid SSH telemetry route")
			}
			route.ID = observability.SSHRouteID(c.RLarkServerSSHAddress)
		default:
			return nil, fmt.Errorf("unsupported telemetry transport")
		}
		if _, exists := routes[route]; exists {
			return nil, fmt.Errorf("duplicate telemetry destination route")
		}
		if target.ProbeOnly {
			if target.Probe == nil {
				return nil, fmt.Errorf("probe-only telemetry requires a diagnostic workload")
			}
			probeOnly = append(probeOnly, route)
		}
		routes[route] = target.Node
		if target.Probe != nil {
			if len(validation.IsDNS1123Subdomain(target.Probe.Domain)) != 0 ||
				len(validation.IsDNS1123Subdomain(target.Probe.Pod)) != 0 || len(probes) == 4 {
				return nil, fmt.Errorf("invalid configured diagnostic workload or more than four probe paths")
			}
			probes[route] = *target.Probe
		}
		destinations[target.Node] = struct{}{}
	}
	if len(routes) == 0 || len(routes) > observability.MaxWindowsPerBatch || len(destinations) > observability.MaxDestinationsPerBatch {
		return nil, fmt.Errorf("invalid telemetry destination count")
	}
	client, err := c.networkTelemetryClient(options)
	if err != nil {
		return nil, err
	}
	endpoint, err := url.JoinPath(c.ClientConfig.ServerAddress, "/api/network-telemetry/v1alpha1/batches")
	if err != nil {
		return nil, fmt.Errorf("build telemetry endpoint: %w", err)
	}
	send := func(ctx context.Context, batch observability.Batch) (time.Duration, error) {
		body, err := json.Marshal(batch)
		if err != nil {
			return 0, fmt.Errorf("encode telemetry: %w", err)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return 0, fmt.Errorf("build telemetry request: %w", err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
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
			if err := receipt.Validate(len(batch.Windows)); err != nil {
				return 0, err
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
	collector := observability.NewBusinessCollector(options.Source, routes, time.Now())
	for route := range probes {
		collector.ConfigureProbe(route)
	}
	for _, route := range probeOnly {
		collector.ConfigureProbeOnly(route)
	}
	return &networkTelemetry{collector: collector, send: send, probes: probes}, nil
}

func readNetworkTelemetry(path string) (networkTelemetryConfig, error) {
	var config networkTelemetryConfig
	file, err := os.Open(path)
	if err != nil {
		return config, fmt.Errorf("open network telemetry configuration: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if err != nil || len(data) > 64<<10 {
		return config, fmt.Errorf("read network telemetry configuration: file unreadable or exceeds 64 KiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return config, fmt.Errorf("decode network telemetry configuration: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return config, fmt.Errorf("network telemetry configuration must contain one JSON object")
	}
	for _, field := range []*string{&config.Certificate, &config.Key} {
		if *field == "" {
			return config, fmt.Errorf("network telemetry requires both certificate and key files")
		}
		if !filepath.IsAbs(*field) {
			*field = filepath.Join(filepath.Dir(path), *field)
		}
	}
	return config, nil
}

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
	if meta[apis.MetaCertRole] != observability.CertificateRole ||
		meta[observability.CertMetaCluster] != options.Source.ClusterID ||
		meta[observability.CertMetaNode] != options.Source.Name ||
		meta[observability.CertMetaNodeUID] != options.Source.UID {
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
