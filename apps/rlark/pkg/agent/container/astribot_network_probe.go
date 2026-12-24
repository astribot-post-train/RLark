package container

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"syscall"
	"time"

	"github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	nodeservermetrics "github.com/rlinf/rlark/apps/rlark/pkg/network/nodeserver"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// ObserveRoutes annotates successful business dials before the adapter starts.
func (a *containerNetworkAdapter) ObserveRoutes() {
	a.observeRoutes = true
}

// resolveNetworkTarget finds a Pod of the domain by name or address; a Pod that is not there has no node.
func (a *containerNetworkAdapter) resolveNetworkTarget(domainID, host string) (*v1alpha1.DomainPeer, v1alpha1.DomainPodInfo, error) {
	domain, err := a.domainPeerLister.DomainPeers(a.globalNamespace).Get(domainID)
	if err != nil {
		return nil, v1alpha1.DomainPodInfo{}, fmt.Errorf("get domain peer: %w", err)
	}
	for _, target := range domain.Spec.Pods {
		if target.Name == host || target.IP == host {
			return domain, target, nil
		}
	}
	return domain, v1alpha1.DomainPodInfo{}, nil
}

func (a *containerNetworkAdapter) routeTo(target v1alpha1.DomainPodInfo) observability.Route {
	route := observability.Route{
		Namespace: target.GlobalNamespace, Node: target.Node,
		Transport: observability.SSHRelay, ID: observability.SSHRouteID(a.sshAddr),
	}
	if target.GlobalNamespace == a.globalNamespace && a.enableSameClusterDirect {
		route.Transport, route.ID = observability.DirectTCP, "direct"
	}
	return route
}

// businessDial counts the dials to target in dial_total, which leaves probes out, and annotates their connections.
func (a *containerNetworkAdapter) businessDial(dial utils.Dial, target v1alpha1.DomainPodInfo) utils.Dial {
	kind := "ssh"
	if a.routeTo(target).Transport == observability.DirectTCP {
		kind = "direct"
	}
	return func(ctx context.Context) (net.Conn, error) {
		conn, err := dial(ctx)
		status := "success"
		if err != nil {
			status = "error"
		}
		nodeservermetrics.Metrics().IncDial(kind, status)
		return a.routedConnection(conn, target), err
	}
}

func (a *containerNetworkAdapter) routedConnection(conn net.Conn, target v1alpha1.DomainPodInfo) net.Conn {
	if !a.observeRoutes || conn == nil {
		return conn
	}
	return &nodeservermetrics.RoutedConnection{Conn: conn, Route: a.routeTo(target)}
}

// reachedBy reports whether route still leads to target, and target has the addresses to dial.
func (a *containerNetworkAdapter) reachedBy(target v1alpha1.DomainPodInfo, route observability.Route) bool {
	current := a.routeTo(target)
	samePlace := current.Node == route.Node && current.Namespace == route.Namespace
	return samePlace && current.Transport == route.Transport && target.IP != "" && target.LocalIP != ""
}

// ProbeNetwork starts at the source Agent and shares the business dial and
// destination proxy. It verifies the fixed workload still belongs to the route.
func (a *containerNetworkAdapter) ProbeNetwork(ctx context.Context, domainID, pod string, route observability.Route) observability.ProbeResult {
	domain, target, err := a.resolveNetworkTarget(domainID, pod)
	if err != nil || !a.reachedBy(target, route) {
		return observability.ProbeResult{Outcome: observability.ProbeRouteMismatch}
	}
	dial, err := a.containerDial(ctx, domain, target, domainID)
	if err != nil {
		return observability.ProbeResult{Outcome: observability.ProbeRouteMismatch}
	}
	return exchangeNetworkProbe(ctx, dial, target.IP)
}

func exchangeNetworkProbe(ctx context.Context, dial utils.Dial, ip string) observability.ProbeResult {
	start := time.Now()
	conn, failure := openProbe(ctx, dial, ip)
	if failure != "" {
		return observability.ProbeResult{Outcome: failure}
	}
	defer func() { _ = conn.Close() }()
	connected := time.Now()
	ctx, cancel := context.WithTimeout(ctx, observability.ProbeTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := observability.ExchangeProbe(conn); err != nil {
		return observability.ProbeResult{Outcome: probeExchangeOutcome(ctx, err)}
	}
	return observability.ProbeResult{
		Outcome: observability.ProbeSucceeded, Connect: connected.Sub(start), RTT: time.Since(connected),
	}
}

// openProbe dials the destination sidecar and has it reach the echo workload, within the setup timeout. A failure
// leaves no connection open.
func openProbe(ctx context.Context, dial utils.Dial, ip string) (conn net.Conn, failure observability.ProbeOutcome) {
	ctx, cancel := context.WithTimeout(ctx, observability.ProbeSetupTimeout)
	defer cancel()
	conn, err := dial(ctx)
	if err != nil {
		return nil, observability.ProbeDialFailed
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer func() {
		stop()
		if failure != "" {
			_ = conn.Close()
		}
	}()
	targetURL := url.URL{
		Scheme: "tcp", Host: net.JoinHostPort(ip, observability.ProbePort),
		RawQuery: observability.ProbeReadyQuery + "=1",
	}
	if _, err := io.WriteString(conn, targetURL.String()+"\n"); err != nil {
		return conn, observability.ProbeDialFailed
	}
	ready, err := observability.ReadProbeReady(conn)
	inTime := stop() && ctx.Err() == nil
	if err != nil || !inTime {
		// Without a verified readiness frame in time (a sidecar that ignores the
		// query, a slow path) the application exchange has not started.
		return conn, observability.ProbeUnconfirmed
	}
	if !ready {
		// The route reached the destination sidecar; only the echo workload is down.
		return conn, observability.ProbeTargetUnavailable
	}
	return conn, ""
}

func probeExchangeOutcome(ctx context.Context, err error) observability.ProbeOutcome {
	var networkError net.Error
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.As(err, &networkError) && networkError.Timeout():
		return observability.ProbeTimedOut
	case errors.Is(err, observability.ErrProbeBusy):
		return observability.ProbeBusy
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return observability.ProbeDisconnected
	default:
		return observability.ProbeFailed
	}
}
