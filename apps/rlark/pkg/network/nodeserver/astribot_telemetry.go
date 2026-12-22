package nodeserver

import (
	"net"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
)

// ObserveBusiness attaches a byte observer before the NodeServer starts.
func (s *NodeServer[C]) ObserveBusiness(observer func(observability.Route) func(bool, int)) {
	s.observeRelay = observer
}

// RoutedConnection annotates an actual upstream dial without affecting I/O.
type RoutedConnection struct {
	net.Conn
	Route observability.Route
}

type measuredConnection struct {
	net.Conn
	record func(int)
}

func (c measuredConnection) Write(data []byte) (int, error) {
	n, err := c.Conn.Write(data)
	if n > 0 {
		c.record(n)
	}
	return n, err
}

// measured returns the two ends of a relay, counting the bytes written to each when the relay is a TCP one over a
// route that telemetry is configured for.
func (s *NodeServer[C]) measured(network string, sidecar, upstream net.Conn) (net.Conn, net.Conn) {
	routed, ok := upstream.(*RoutedConnection)
	if s.observeRelay == nil || network != "tcp" || !ok {
		return sidecar, upstream
	}
	record := s.observeRelay(routed.Route)
	if record == nil {
		metrics.unmatchedTelemetryRoutes.Inc()
		return sidecar, upstream
	}
	return measuredConnection{Conn: sidecar, record: func(n int) { record(false, n) }},
		measuredConnection{Conn: routed.Conn, record: func(n int) { record(true, n) }}
}
