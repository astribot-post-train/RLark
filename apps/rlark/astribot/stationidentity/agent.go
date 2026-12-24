package stationidentity

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

type AgentConfig struct {
	APIURL                   string
	ClusterID                string
	TokenFile                string
	CAFile                   string
	Interval                 time.Duration
	RequestLimit             time.Duration
	ProbeAddress             string
	WireguardObservationFile string
	// NetworkIdentityFile is where the node's gateway publishes its public
	// key, NetworkConfigFile where the agent stores the configuration
	// computed for the node.
	NetworkIdentityFile string
	NetworkConfigFile   string
}

// pendingEnrollmentRetry is how soon a node asks again while its enrollment is
// being answered. It stays above the observation rate limit of one per second.
const pendingEnrollmentRetry = 5 * time.Second

type Agent struct {
	config AgentConfig
	// apiAddress is the host and port of config.APIURL.
	apiAddress           string
	client               *http.Client
	read                 func(string) ([]byte, error)
	post                 func(ctx context.Context, path string, body []byte) (int, []byte, error)
	now                  func() time.Time
	mu                   sync.RWMutex
	lastSuccessfulReport time.Time
	// The last finished round of peer probes, sent with the next report, and whether a round is running.
	peerProbes []v1alpha1.StationProbe
	probing    bool
	observe    func() (Observation, error)
	probe      func(context.Context, string) (time.Duration, *time.Duration, error)
	program    v1alpha1.AgentProgram
}

func NewAgent(config AgentConfig) (*Agent, error) {
	agent, err := newAgent(config, os.ReadFile, time.Now)
	if err != nil {
		return nil, err
	}
	// The file this process was started from: read once, it cannot change.
	if agent.program.Digest, err = fileDigest("/proc/self/exe"); err != nil {
		return nil, err
	}
	return agent, nil
}

func newAgent(config AgentConfig, read func(string) ([]byte, error), now func() time.Time) (*Agent, error) {
	// The Pod's token goes to Station API over verified TLS only.
	api, valid := httpsOrigin(config.APIURL)
	if !valid || config.ClusterID == "" || config.TokenFile == "" {
		return nil, errors.New("an HTTPS Station API URL, the cluster ID and the projected token path are required")
	}
	client, err := newStationHTTPClient(read, config.CAFile, config.RequestLimit)
	if err != nil {
		return nil, err
	}
	agent := &Agent{config: config, apiAddress: net.JoinHostPort(api.Hostname(), cmp.Or(api.Port(), "443")),
		client: client, read: read, now: now, observe: collectSystemObservation, probe: stationPeerProbe}
	agent.post = agent.send
	return agent, nil
}

func (a *Agent) Run(ctx context.Context) error {
	probeServer := &http.Server{
		Addr: a.config.ProbeAddress, Handler: a.probeHandler(),
		ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 3 * time.Second,
		WriteTimeout: 3 * time.Second, IdleTimeout: 10 * time.Second,
	}
	listener, err := net.Listen("tcp", a.config.ProbeAddress)
	if err != nil {
		return fmt.Errorf("listen for Station agent health probes: %w", err)
	}
	go func() { _ = probeServer.Serve(listener) }()
	defer probeServer.Close()
	backoff, enrollment, reported := time.Second, "", ""
	maxBackoff := min(a.config.Interval, 30*time.Second)
	for {
		// A refused report is tried again sooner, and does not keep the node
		// from asking for its network: its tunnel document must not hang on
		// what station-api makes of an observation.
		wait, refusal := a.config.Interval, ""
		if err := a.Report(ctx); err != nil {
			wait, refusal = backoff, err.Error()
			backoff = min(backoff*2, maxBackoff)
		} else {
			backoff = time.Second
		}
		if ctx.Err() != nil {
			return nil
		}
		if refusal != reported {
			reported = refusal
			fmt.Fprintln(os.Stderr, "observation:", cmp.Or(reported, "accepted"))
		}
		state, err := a.Enroll(ctx)
		if err != nil {
			state = err.Error()
		}
		if state != enrollment {
			enrollment = state
			fmt.Fprintln(os.Stderr, "network enrollment:", state)
		}
		// The controller answers a new request within seconds; do not
		// make a joining node wait a whole interval for it.
		if state == "pending" {
			wait = min(wait, pendingEnrollmentRetry)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

func (a *Agent) Report(ctx context.Context) error {
	observation, err := a.observe()
	if err != nil {
		return fmt.Errorf("collect Station observation: %w", err)
	}
	observation.Agent = a.program
	observation.Wireguard, observation.Gateway = readWireguardSnapshot(a.config.WireguardObservationFile, a.now())
	// Peer probes take up to their budget, and a joining node waits on its first report: a report carries the last
	// finished round instead of waiting for one. The first report after a start has none (NetworkVerified stays
	// Unknown); the round it starts goes with the next.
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
	body, _ := json.Marshal(observationRequest{ClusterID: a.config.ClusterID, Observation: observation})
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

// A missing, malformed or stale snapshot (one without the gateway's statement
// of itself among them) clears the previous observation while leaving the
// identity heartbeat independent of the network container. What the gateway
// states of itself goes with the snapshot: a gateway that is not reconciling
// is not known to understand anything.
func readWireguardSnapshot(path string, now time.Time) (*wireguardObservation, *v1alpha1.GatewayProgram) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, wireguardObservationBytes+1))
	if err != nil || len(data) > wireguardObservationBytes {
		return nil, nil
	}
	var snapshot struct {
		ObservedAt time.Time                `json:"observedAt"`
		Gateway    *v1alpha1.GatewayProgram `json:"gateway"`
		wireguardObservation
	}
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
	if snapshot.wireguardObservation.validate(now) != nil {
		return nil, nil
	}
	return &snapshot.wireguardObservation, snapshot.Gateway
}

func collectSystemObservation() (Observation, error) {
	data, err := os.Open("/proc/stat")
	if err != nil {
		return Observation{}, err
	}
	defer func() { _ = data.Close() }()
	bootTime, err := parseBootTime(data)
	if err != nil {
		return Observation{}, err
	}
	return Observation{BootTime: &bootTime}, nil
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

func (a *Agent) probeHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.RLock()
		last := a.lastSuccessfulReport
		a.mu.RUnlock()
		if last.IsZero() || a.now().Sub(last) > 2*a.config.Interval+a.config.RequestLimit {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

// send posts body to Station API as the node's Pod, with its projected token as it is now (it rotates), and
// answers the status and what came back.
func (a *Agent) send(ctx context.Context, path string, body []byte) (int, []byte, error) {
	token, err := a.read(a.config.TokenFile)
	if err != nil {
		return 0, nil, errors.New("read projected Station token")
	}
	requestCtx, cancel := context.WithTimeout(ctx, a.config.RequestLimit)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, strings.TrimRight(a.config.APIURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	response, err := a.client.Do(request)
	if err != nil {
		return 0, nil, fmt.Errorf("send to Station API: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, data, err
}
