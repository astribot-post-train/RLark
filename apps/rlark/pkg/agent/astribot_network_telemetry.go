package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type networkTelemetry struct {
	collector *observability.BusinessCollector
	probes    map[observability.Route]telemetryProbe
	client    *http.Client
	endpoint  string
}

// probedNetwork is the container network, whose paths are probed.
type probedNetwork interface {
	ObserveRoutes()
	ProbeNetwork(ctx context.Context, domainID, pod string, route observability.Route) observability.ProbeResult
}

// observedRelays is the node server, whose relays report the bytes they carry.
type observedRelays interface {
	ObserveBusiness(func(observability.Route) func(bool, int))
}

// startNetworkTelemetry observes the node server's relays, probes the configured paths and reports both, when
// --network-telemetry-config is set. The node serves its workloads whether or not telemetry can start.
func (n *nodeAgent) startNetworkTelemetry(ctx context.Context, parts *together, network probedNetwork, relays observedRelays) {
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
	paths, err := c.telemetryPaths(options)
	if err != nil {
		return nil, err
	}
	client, err := c.networkTelemetryClient(options)
	if err != nil {
		return nil, err
	}
	endpoint, err := url.JoinPath(c.ClientConfig.ServerAddress, "/api/"+observability.BatchPath)
	if err != nil {
		return nil, fmt.Errorf("build telemetry endpoint: %w", err)
	}
	collector := observability.NewBusinessCollector(options.Source, paths.destinations, time.Now())
	for route := range paths.probes {
		collector.ConfigureProbe(route)
	}
	for _, route := range paths.probeOnly {
		collector.ConfigureProbeOnly(route)
	}
	return &networkTelemetry{collector: collector, probes: paths.probes, client: client, endpoint: endpoint}, nil
}
