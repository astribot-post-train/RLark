package stationidentity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

// Enroll registers the node's WireGuard public key under the agent's verified
// identity and stores the configuration station-api computed for it where the
// gateway container reads it. A pending or failed enrollment leaves the last
// stored configuration in place: the tunnel never depends on station-api
// being reachable.
func (a *Agent) Enroll(ctx context.Context) (string, error) {
	identity, err := a.read(a.config.NetworkIdentityFile)
	if err != nil {
		return "", errors.New("the gateway has not published its public key")
	}
	var published struct {
		PublicKey string `json:"publicKey"`
	}
	if err := json.Unmarshal(identity, &published); err != nil || published.PublicKey == "" {
		return "", errors.New("gateway identity file is invalid")
	}
	request := NetworkEnrollmentRequest{ClusterID: a.config.ClusterID, PublicKey: published.PublicKey}
	if address := a.localAddress(); address != "" {
		request.Addresses = []string{address}
	}
	body, _ := json.Marshal(request)
	status, data, err := a.post(ctx, "/v1/network/enrollments", body)
	if err != nil {
		return "", err
	}
	if status == http.StatusConflict {
		return "pending", nil
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("Station API rejected network enrollment with HTTP %d", status)
	}
	var answer NetworkEnrollmentAnswer
	if err := json.Unmarshal(data, &answer); err != nil {
		return "", errors.New("decode network enrollment answer")
	}
	if answer.State != "enrolled" || len(answer.Config) == 0 {
		return answer.State, nil
	}
	// The hash is of the document as station-controller computed it: one altered on its way here stays off the tunnel.
	if hexDigest(answer.Config) != answer.ConfigHash {
		return "", errors.New("network configuration does not match its hash")
	}
	return answer.State, a.storeNetworkConfig(answer.Config)
}

// storeNetworkConfig replaces the file the gateway container reads, in one step and only when it changes.
func (a *Agent) storeNetworkConfig(config []byte) error {
	target := a.config.NetworkConfigFile
	if current, err := os.ReadFile(target); err == nil && bytes.Equal(current, config) {
		return nil
	}
	file, err := os.CreateTemp(filepath.Dir(target), ".station-network-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(0644); err == nil {
		_, err = file.Write(config)
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), target)
}

// localAddress is the source address the node uses towards station-api. A UDP
// connect selects it from the routing table without sending a packet.
func (a *Agent) localAddress() string {
	connection, err := net.Dial("udp4", a.apiAddress)
	if err != nil {
		return ""
	}
	defer connection.Close()
	return connection.LocalAddr().(*net.UDPAddr).IP.String()
}

// stationPeerProbeBudget bounds a round of peer probes, and the response time Station API takes from one.
const stationPeerProbeBudget = 3 * time.Second

// probePeers checks the tunnel end to end: it opens a TCP connection to every
// configured peer's tunnel address on the port the agents serve their health
// probes on, which every network node listens on. A reply proves the route,
// both directions of the tunnel and the peer's host; a heartbeat alone proves
// none of them. The targets come from the configuration computed for this
// node, so a node without one reports no probes.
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
		// The first prefix of a peer is its own tunnel address.
		if len(peer.AllowedIPs) > 0 && strings.HasSuffix(peer.AllowedIPs[0], "/32") && len(probes) < 256 {
			probes = append(probes, v1alpha1.StationProbe{Target: strings.TrimSuffix(peer.AllowedIPs[0], "/32"), Via: config.Interface})
		}
	}
	probeCtx, cancel := context.WithTimeout(ctx, min(a.config.RequestLimit, stationPeerProbeBudget))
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
