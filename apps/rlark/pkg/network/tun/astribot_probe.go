package tun

import (
	"net"
	"net/url"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// isProbe tells a network probe's connection from business traffic to the same port.
func isProbe(port string, query url.Values) bool {
	return port == observability.ProbePort && query.Get(observability.ProbeReadyQuery) == "1"
}

// relayProbe relays a probe like any TCP connection, but first answers one frame that says whether the target was
// reached.
func relayProbe(conn *utils.WrapConn, host, port string) {
	target, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), observability.ProbeTargetTimeout)
	if err != nil {
		log.GetLogger().Error(nil, "Failed to connect to tcp target", "host", host, "port", port, "err", err)
		_ = observability.WriteProbeReady(conn, false)
		return
	}
	defer func() { _ = target.Close() }()
	if err := observability.WriteProbeReady(conn, true); err != nil {
		return
	}
	_, _ = utils.RelayConnections(target, conn, "target", "client")
}
