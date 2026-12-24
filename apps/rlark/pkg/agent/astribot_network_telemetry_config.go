package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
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

// networkTelemetryConfig is the file --network-telemetry-config names.
type networkTelemetryConfig struct {
	Source       observability.NodeRef  `json:"source"`
	Certificate  string                 `json:"certificate"`
	Key          string                 `json:"key"`
	Destinations []telemetryDestination `json:"destinations"`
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

// telemetryPaths are the configured destinations by the route this node's traffic to them takes: all of them, the ones
// that are probed and the ones that are only probed.
type telemetryPaths struct {
	destinations map[observability.Route]observability.NodeRef
	probes       map[observability.Route]telemetryProbe
	probeOnly    []observability.Route
}

// telemetryPaths checks the configured destinations against the limits of one batch and returns their paths.
func (c Config) telemetryPaths(options networkTelemetryConfig) (telemetryPaths, error) {
	paths := telemetryPaths{
		destinations: make(map[observability.Route]observability.NodeRef, len(options.Destinations)),
		probes:       make(map[observability.Route]telemetryProbe),
	}
	nodes := make(map[observability.NodeRef]struct{})
	for _, target := range options.Destinations {
		route, err := c.telemetryRoute(options.Source, target)
		if err != nil {
			return paths, err
		}
		if _, exists := paths.destinations[route]; exists {
			return paths, fmt.Errorf("duplicate telemetry destination route")
		}
		paths.destinations[route] = target.Node
		nodes[target.Node] = struct{}{}
		if target.ProbeOnly {
			if target.Probe == nil {
				return paths, fmt.Errorf("probe-only telemetry requires a diagnostic workload")
			}
			paths.probeOnly = append(paths.probeOnly, route)
		}
		if target.Probe != nil {
			if !target.Probe.valid() || len(paths.probes) == maxProbes {
				return paths, fmt.Errorf("invalid configured diagnostic workload or more than four probe paths")
			}
			paths.probes[route] = *target.Probe
		}
	}
	routes := len(paths.destinations)
	if routes == 0 || routes > observability.MaxWindowsPerBatch || len(nodes) > observability.MaxDestinationsPerBatch {
		return paths, fmt.Errorf("invalid telemetry destination count")
	}
	return paths, nil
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
