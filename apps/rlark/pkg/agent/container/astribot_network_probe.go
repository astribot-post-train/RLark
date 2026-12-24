package container

import (
	"context"
	"errors"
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

func (a *containerNetworkAdapter) routedConnection(conn net.Conn, target v1alpha1.DomainPodInfo, transport observability.Transport, id string) net.Conn {
	if !a.observeRoutes || conn == nil {
		return conn
	}
	return &nodeservermetrics.RoutedConnection{Conn: conn, Route: observability.Route{
		Namespace: target.GlobalNamespace, Node: target.Node, Transport: transport, ID: id,
	}}
}

func recordDialMetric(business bool, mode string, err error) {
	if !business {
		return
	}
	status := "success"
	if err != nil {
		status = "error"
	}
	nodeservermetrics.Metrics().IncDial(mode, status)
}

// ProbeNetwork starts at the source Agent and shares the business dial and
// destination proxy. It verifies the fixed workload still belongs to the route.
func (a *containerNetworkAdapter) ProbeNetwork(ctx context.Context, domainID, pod string, route observability.Route) observability.ProbeResult {
	domain, target, err := a.resolveNetworkTarget(domainID, pod)
	if err != nil || target.Node != route.Node || target.GlobalNamespace != route.Namespace ||
		net.ParseIP(target.IP) == nil || net.ParseIP(target.LocalIP) == nil {
		return observability.ProbeResult{Outcome: observability.ProbeRouteMismatch}
	}
	transport := observability.SSHRelay
	if target.GlobalNamespace == a.globalNamespace && a.enableSameClusterDirect {
		transport = observability.DirectTCP
	}
	if transport != route.Transport {
		return observability.ProbeResult{Outcome: observability.ProbeRouteMismatch}
	}
	dial, err := a.containerDial(ctx, domain, target, domainID, false)
	if err != nil {
		return observability.ProbeResult{Outcome: observability.ProbeRouteMismatch}
	}
	return exchangeNetworkProbe(ctx, dial, target.IP)
}

func exchangeNetworkProbe(ctx context.Context, dial utils.Dial, ip string) observability.ProbeResult {
	setupCtx, cancelSetup := context.WithTimeout(ctx, observability.ProbeSetupTimeout)
	defer cancelSetup()
	start := time.Now()
	conn, err := dial(setupCtx)
	if err != nil {
		return observability.ProbeResult{Outcome: observability.ProbeDialFailed}
	}
	defer func() { _ = conn.Close() }()
	stopSetup := context.AfterFunc(setupCtx, func() { _ = conn.Close() })
	defer stopSetup()
	targetURL := url.URL{
		Scheme: "tcp", Host: net.JoinHostPort(ip, observability.ProbePort),
		RawQuery: observability.ProbeReadyQuery + "=1",
	}
	if _, err := io.WriteString(conn, targetURL.String()+"\n"); err != nil {
		return observability.ProbeResult{Outcome: observability.ProbeDialFailed}
	}
	ready, err := observability.ReadProbeReady(conn)
	setupInTime := stopSetup() && setupCtx.Err() == nil
	if err != nil || !setupInTime {
		// Without a verified readiness frame in time (a sidecar that ignores the
		// query, a slow path) the application exchange has not started.
		return observability.ProbeResult{Outcome: observability.ProbeUnconfirmed}
	}
	cancelSetup()
	if !ready {
		// The route reached the destination sidecar; only the echo workload is down.
		return observability.ProbeResult{Outcome: observability.ProbeTargetUnavailable}
	}
	connected := time.Now()
	exchangeCtx, cancelExchange := context.WithTimeout(ctx, observability.ProbeTimeout)
	defer cancelExchange()
	stopExchange := context.AfterFunc(exchangeCtx, func() { _ = conn.Close() })
	defer stopExchange()
	if err := observability.ExchangeProbe(conn); err != nil {
		return observability.ProbeResult{Outcome: probeExchangeOutcome(exchangeCtx, err)}
	}
	return observability.ProbeResult{
		Outcome: observability.ProbeSucceeded, Connect: connected.Sub(start), RTT: time.Since(connected),
	}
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
