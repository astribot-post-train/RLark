package stationagent

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

// probePeers connects to every configured peer's tunnel address on the port the agents serve their health probes on. A
// reply proves the route, both directions of the tunnel and the peer's host, of which a heartbeat proves none. A node
// without a configuration reports no probes.
func (a *Agent) probePeers(ctx context.Context) []v1alpha1.StationProbe {
	data, err := os.ReadFile(a.config.NetworkConfigFile)
	if err != nil {
		return nil
	}
	var config tunneldoc.NodeConfig
	if json.Unmarshal(data, &config) != nil {
		return nil
	}
	probes := make([]v1alpha1.StationProbe, 0, len(config.Peers))
	for _, peer := range config.Peers {
		if len(peer.AllowedIPs) == 0 {
			continue
		}
		// The first prefix of a peer is its own tunnel address.
		if address, single := strings.CutSuffix(peer.AllowedIPs[0], "/32"); single {
			probes = append(probes, v1alpha1.StationProbe{Target: address, Via: config.Interface})
		}
	}
	probes = probes[:min(len(probes), stationidentity.MaxProbes)]
	probeCtx, cancel := context.WithTimeout(ctx, min(a.config.RequestLimit, stationidentity.PeerProbeBudget))
	defer cancel()
	var wait sync.WaitGroup
	for i := range probes {
		wait.Go(func() { a.probePeer(probeCtx, &probes[i]) })
	}
	wait.Wait()
	return probes
}

// probePeer fills in how the peer of the probe's target answered.
func (a *Agent) probePeer(ctx context.Context, probe *v1alpha1.StationProbe) {
	_, port, _ := net.SplitHostPort(a.config.ProbeAddress)
	connect, response, err := a.probe(ctx, net.JoinHostPort(probe.Target, port))
	if err == nil {
		millis := connect.Milliseconds()
		probe.OK, probe.RTTMillis = true, &millis
	}
	if response != nil {
		micros := response.Microseconds()
		probe.ResponseMicros = &micros
	}
}

// stationPeerProbe separates TCP setup from the health request made over the connected peer socket: a peer whose health
// request fails still gives the TCP observation.
func stationPeerProbe(ctx context.Context, address string) (time.Duration, *time.Duration, error) {
	started := time.Now()
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp4", address)
	if err != nil {
		return 0, nil, err
	}
	connect := time.Since(started)
	defer func() { _ = connection.Close() }()
	deadline, _ := ctx.Deadline()
	_ = connection.SetDeadline(deadline)
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/healthz", nil)
	request.Close = true
	started = time.Now()
	if err := request.Write(connection); err != nil {
		return connect, nil, nil
	}
	answer, err := http.ReadResponse(bufio.NewReader(io.LimitReader(connection, 16<<10)), request)
	// Station API refuses the whole report, and the node's heartbeat with it, for a longer response than the budget.
	elapsed := min(time.Since(started), stationidentity.PeerProbeBudget)
	if err != nil || answer.StatusCode != http.StatusOK {
		return connect, nil, nil
	}
	return connect, &elapsed, nil
}
