// Package stationagent is the agent of a node (cmd/station-agent): it reports the node to Station API, enrolls its
// WireGuard key and probes its peers through the tunnel.
package stationagent

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationclient"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/sha256hex"
)

// Config is what the agent is started with.
type Config struct {
	APIURL                   string
	ClusterID                string
	TokenFile                string
	CAFile                   string
	Interval                 time.Duration
	RequestLimit             time.Duration
	ProbeAddress             string
	WireguardObservationFile string
	// NetworkIdentityFile is where the node's gateway publishes its public key, NetworkConfigFile where the agent
	// stores the configuration computed for the node.
	NetworkIdentityFile string
	NetworkConfigFile   string
}

// pendingEnrollmentRetry is how soon a node asks again while its enrollment is being answered. It stays above the
// observation rate limit of one per second.
const pendingEnrollmentRetry = 5 * time.Second

// Agent reports the node it runs on to Station API and stores the network configuration computed for the node.
type Agent struct {
	config Config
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
	observe    func() (stationidentity.Observation, error)
	probe      func(context.Context, string) (time.Duration, *time.Duration, error)
	program    v1alpha1.AgentProgram
}

// New is the agent of the config, which states the program it was started from.
func New(config Config) (*Agent, error) {
	agent, err := newAgent(config, os.ReadFile, time.Now)
	if err != nil {
		return nil, err
	}
	// The file this process was started from: read once, it cannot change.
	if agent.program.Digest, err = sha256hex.OfFile("/proc/self/exe"); err != nil {
		return nil, err
	}
	return agent, nil
}

func newAgent(config Config, read func(string) ([]byte, error), now func() time.Time) (*Agent, error) {
	// The Pod's token goes to Station API over verified TLS only.
	api, valid := stationclient.HTTPSOrigin(config.APIURL)
	if !valid || config.ClusterID == "" || config.TokenFile == "" {
		return nil, errors.New("an HTTPS Station API URL, the cluster ID and the projected token path are required")
	}
	client, err := stationclient.NewHTTPClient(read, config.CAFile, config.RequestLimit)
	if err != nil {
		return nil, err
	}
	agent := &Agent{config: config, apiAddress: net.JoinHostPort(api.Hostname(), cmp.Or(api.Port(), "443")),
		client: client, read: read, now: now, observe: collectSystemObservation, probe: stationPeerProbe}
	agent.post = agent.send
	return agent, nil
}

// Run reports and enrolls until ctx ends, and says on stderr when the answer to either changes.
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
		// A refused report is tried again sooner, and does not keep the node from asking for its network: its tunnel
		// document must not hang on what Station API makes of an observation.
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
		// The controller answers a new request within seconds; do not make a joining node wait a whole interval for it.
		if state == stationidentity.EnrollmentPending {
			wait = min(wait, pendingEnrollmentRetry)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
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
