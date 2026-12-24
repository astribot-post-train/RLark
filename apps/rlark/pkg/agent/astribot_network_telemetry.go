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
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// maxProbes is how many diagnostic paths one node may be configured to probe.
const maxProbes = 4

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
	client    *http.Client
	endpoint  string
}

type networkTelemetryConfig struct {
	Source       observability.NodeRef  `json:"source"`
	Certificate  string                 `json:"certificate"`
	Key          string                 `json:"key"`
	Destinations []telemetryDestination `json:"destinations"`
}

// startNetworkTelemetry observes the node server's relays, probes the configured paths and reports both, when
// --network-telemetry-config is set. The node serves its workloads whether or not telemetry can start.
func (n *nodeAgent) startNetworkTelemetry(ctx context.Context, parts *together, network interface {
	ObserveRoutes()
	ProbeNetwork(ctx context.Context, domainID, pod string, route observability.Route) observability.ProbeResult
}, relays interface {
	ObserveBusiness(func(observability.Route) func(bool, int))
}) {
	if n.a.config.NetworkTelemetryConfig == "" {
		return
	}
	logger := log.FromContext(ctx).WithName("nodeAgent")
	telemetry, err := n.a.config.buildNetworkTelemetry()
	if err != nil {
		logger.Error(err, "Network telemetry is unavailable")
		return
	}
	network.ObserveRoutes()
	relays.ObserveBusiness(telemetry.collector.Observer)
	for route, target := range telemetry.probes {
		parts.Go(func() error {
			telemetry.collector.RunProbe(ctx, route, func(probeCtx context.Context) observability.ProbeResult {
				return network.ProbeNetwork(probeCtx, target.Domain, target.Pod, route)
			})
			return nil
		})
	}
	parts.Go(func() error {
		telemetry.collector.Run(ctx, telemetry.send, func(err error) {
			logger.V(1).Info("Network telemetry delivery issue", "error", err)
		}, func() {
			logger.Info("Network telemetry buffer full; discarded oldest batch")
		})
		return nil
	})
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
	nodes := make(map[observability.NodeRef]struct{})
	probes := make(map[observability.Route]telemetryProbe)
	var probeOnly []observability.Route
	for _, target := range options.Destinations {
		route, err := c.telemetryRoute(options.Source, target)
		if err != nil {
			return nil, err
		}
		if _, exists := routes[route]; exists {
			return nil, fmt.Errorf("duplicate telemetry destination route")
		}
		routes[route] = target.Node
		nodes[target.Node] = struct{}{}
		if target.ProbeOnly {
			if target.Probe == nil {
				return nil, fmt.Errorf("probe-only telemetry requires a diagnostic workload")
			}
			probeOnly = append(probeOnly, route)
		}
		if target.Probe != nil {
			if !target.Probe.valid() || len(probes) == maxProbes {
				return nil, fmt.Errorf("invalid configured diagnostic workload or more than four probe paths")
			}
			probes[route] = *target.Probe
		}
	}
	if len(routes) == 0 || len(routes) > observability.MaxWindowsPerBatch || len(nodes) > observability.MaxDestinationsPerBatch {
		return nil, fmt.Errorf("invalid telemetry destination count")
	}
	client, err := c.networkTelemetryClient(options)
	if err != nil {
		return nil, err
	}
	endpoint, err := url.JoinPath(c.ClientConfig.ServerAddress, "/api/"+observability.BatchPath)
	if err != nil {
		return nil, fmt.Errorf("build telemetry endpoint: %w", err)
	}
	collector := observability.NewBusinessCollector(options.Source, routes, time.Now())
	for route := range probes {
		collector.ConfigureProbe(route)
	}
	for _, route := range probeOnly {
		collector.ConfigureProbeOnly(route)
	}
	return &networkTelemetry{collector: collector, probes: probes, client: client, endpoint: endpoint}, nil
}

// telemetryRoute checks a configured destination and returns the route this node's traffic to it takes.
func (c Config) telemetryRoute(source observability.NodeRef, target telemetryDestination) (observability.Route, error) {
	if !target.Node.Valid() || target.Node == source || len(validation.IsDNS1123Label(target.Namespace)) != 0 {
		return observability.Route{}, fmt.Errorf("invalid telemetry destination")
	}
	route := observability.Route{Namespace: target.Namespace, Node: target.Node.Name, Transport: target.Transport}
	directNamespace := c.EnableSameClusterDirect && target.Namespace == c.ClientConfig.ServerNamespace
	switch target.Transport {
	case observability.DirectTCP:
		if !directNamespace || target.Node.ClusterID != source.ClusterID {
			return observability.Route{}, fmt.Errorf("direct telemetry requires an enabled local route")
		}
		route.ID = "direct"
	case observability.SSHRelay:
		if directNamespace || c.RLarkServerSSHAddress == "" {
			return observability.Route{}, fmt.Errorf("invalid SSH telemetry route")
		}
		route.ID = observability.SSHRouteID(c.RLarkServerSSHAddress)
	default:
		return observability.Route{}, fmt.Errorf("unsupported telemetry transport")
	}
	return route, nil
}

func (p telemetryProbe) valid() bool {
	return len(validation.IsDNS1123Subdomain(p.Domain)) == 0 && len(validation.IsDNS1123Subdomain(p.Pod)) == 0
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

func readNetworkTelemetry(path string) (networkTelemetryConfig, error) {
	var config networkTelemetryConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return config, fmt.Errorf("read network telemetry configuration: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return config, fmt.Errorf("decode network telemetry configuration: %w", err)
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
