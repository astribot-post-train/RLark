package stationagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

// Report sends one observation of the node, with the last finished round of peer probes, and starts the next round.
func (a *Agent) Report(ctx context.Context) error {
	observation, err := a.observe()
	if err != nil {
		return fmt.Errorf("collect Station observation: %w", err)
	}
	observation.Agent = a.program
	observation.Wireguard, observation.Gateway = readWireguardSnapshot(a.config.WireguardObservationFile, a.now())
	// A joining node waits on its first report: no report waits for a round of probes, and the first after a start has
	// none (NetworkVerified stays Unknown).
	a.mu.Lock()
	observation.Probes = a.peerProbes
	start := !a.probing
	a.probing = true
	a.mu.Unlock()
	if start {
		go func() {
			probes := a.probePeers(ctx)
			a.mu.Lock()
			a.peerProbes, a.probing = probes, false
			a.mu.Unlock()
		}()
	}
	body, _ := json.Marshal(stationidentity.ObservationRequest{ClusterID: a.config.ClusterID, Observation: observation})
	status, reply, err := a.post(ctx, "/v1/observations", body)
	if err != nil {
		return err
	}
	if status != http.StatusAccepted {
		// The reason is the API's, said in its body: without it a rejection cannot be told from another.
		return fmt.Errorf("Station API rejected observation with HTTP %d: %.300s", status, reply)
	}
	a.mu.Lock()
	a.lastSuccessfulReport = a.now().UTC()
	a.mu.Unlock()
	return nil
}

// wireguardObservationBytes bounds the snapshot: a peer takes about 140 bytes.
const wireguardObservationBytes = 256 * 1024

// readWireguardSnapshot reads what the gateway observed of the tunnel and states of itself. A missing, malformed or
// stale snapshot is none of either: the heartbeat does not hang on the network container, and a gateway that is not
// reconciling is not known to understand anything.
func readWireguardSnapshot(path string, now time.Time) (*stationidentity.WireguardObservation, *v1alpha1.GatewayProgram) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, wireguardObservationBytes+1))
	if err != nil || len(data) > wireguardObservationBytes {
		return nil, nil
	}
	var snapshot nodeapi.GatewayObservation
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&snapshot) != nil {
		return nil, nil
	}
	current := !snapshot.ObservedAt.After(now.Add(5*time.Second)) && now.Sub(snapshot.ObservedAt) <= 30*time.Second
	if snapshot.Gateway == nil || !current {
		return nil, nil
	}
	// Station API refuses the whole report, and the node's heartbeat with it, for an invalid snapshot.
	wireguard := &stationidentity.WireguardObservation{
		Interface: snapshot.Interface, PublicKey: snapshot.PublicKey, Addresses: snapshot.Addresses, Peers: snapshot.Peers,
	}
	if wireguard.Validate(now) != nil {
		return nil, nil
	}
	return wireguard, (*v1alpha1.GatewayProgram)(snapshot.Gateway)
}

func collectSystemObservation() (stationidentity.Observation, error) {
	data, err := os.Open("/proc/stat")
	if err != nil {
		return stationidentity.Observation{}, err
	}
	defer func() { _ = data.Close() }()
	bootTime, err := parseBootTime(data)
	if err != nil {
		return stationidentity.Observation{}, err
	}
	return stationidentity.Observation{BootTime: &bootTime}, nil
}

func parseBootTime(reader io.Reader) (time.Time, error) {
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || fields[0] != "btime" {
			continue
		}
		if len(fields) != 2 {
			return time.Time{}, errors.New("invalid /proc/stat btime field")
		}
		seconds, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || seconds <= 0 {
			return time.Time{}, errors.New("invalid /proc/stat boot time")
		}
		return time.Unix(seconds, 0).UTC(), nil
	}
	if err := scanner.Err(); err != nil {
		return time.Time{}, err
	}
	return time.Time{}, errors.New("/proc/stat has no btime field")
}
