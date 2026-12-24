package containernode

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/idlerelay"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

// machine is what an admitted machine has outside Kubernetes: the paths the
// site's programs expect, the tunnel service and the redeemed admission.
type machine struct {
	cfg Config
	// root is "" on the machine; tests put the machine's paths under a directory.
	root string
}

// restore puts the node's kept state where the site's programs and its
// DaemonSets' hostPaths expect a machine's: the WireGuard key, the tunnel's
// configuration, the gateway program the keeper replaces, and the unit drop-ins.
func (m *machine) restore() error {
	for link, kept := range map[string]string{
		"/var/lib/station/wg": "wg",
		"/etc/rlark/station":  "station",
		"/opt/rlark/bin":      "bin",
		"/etc/systemd/system/rlark-station-gateway.service.d": "unit.d",
	} {
		link, kept = filepath.Join(m.root, link), filepath.Join(m.cfg.StateDirectory, kept)
		if err := os.MkdirAll(kept, 0755); err != nil {
			return err
		}
		if current, _ := os.Readlink(link); current == kept {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
			return err
		}
		_ = os.Remove(link) // an empty directory or a link elsewhere; anything else fails below
		if err := os.Symlink(kept, link); err != nil {
			return err
		}
	}
	return nil
}

// runTunnel is the tunnel unit of an admitted machine (lib.sh, tunnel_service)
// with no systemd: its ExecStartPre, the ExecStartPre lines of its drop-ins
// (the keeper's trial guard), and Restart=always with RestartSec=2, which the
// keeper relies on after it stops the program to put a new one in its place.
func (m *machine) runTunnel(ctx context.Context) error {
	program := filepath.Join(m.root, "/opt/rlark/bin/station-gateway")
	for ; ctx.Err() == nil; sleep(ctx, 2*time.Second) {
		if err := m.prepareTunnel(ctx); err != nil {
			slog.Warn("prepare the tunnel service", "error", err)
			continue
		}
		gateway := exec.CommandContext(ctx, program, "--config", "/etc/rlark/station/bootstrap.json",
			"--computed-config", "/run/station-network/config.json", "--identity-file", "/run/station-observation/identity.json",
			"--observation-file", "/run/station-observation/wireguard.json", "--prune-routes", "--hosts-file", "/etc/hosts",
			"--resolv-file", "/etc/rlark/station/resolv.conf")
		gateway.Stdout, gateway.Stderr = os.Stderr, os.Stderr
		// Marked like a container, so a restarted agent kills a gateway an
		// agent that crashed left behind instead of running a second one.
		gateway.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		gateway.Env = append(os.Environ(), markerVariable+"=tunnel")
		gateway.Cancel = func() error { return gateway.Process.Signal(syscall.SIGTERM) }
		gateway.WaitDelay = 10 * time.Second
		slog.Warn("station-gateway ended", "error", gateway.Run())
	}
	return nil
}

// prepareTunnel runs what the unit and its drop-ins run before each start; a
// failure fails the start, as systemd's does.
func (m *machine) prepareTunnel(ctx context.Context) error {
	network := filepath.Join(m.root, "/run/station-network")
	if err := os.MkdirAll(filepath.Join(m.root, "/run/station-observation"), 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(network, 0755); err != nil {
		return err
	}
	// station-agent, which writes the computed configuration there, runs as 65532.
	if err := os.Chown(network, 65532, -1); err != nil {
		return err
	}
	dropIns, _ := filepath.Glob(filepath.Join(m.root, "/etc/systemd/system/rlark-station-gateway.service.d/*.conf"))
	for _, dropIn := range dropIns {
		data, err := os.ReadFile(dropIn)
		if err != nil {
			return err
		}
		for lines := bufio.NewScanner(bytes.NewReader(data)); lines.Scan(); {
			line, ok := strings.CutPrefix(strings.TrimSpace(lines.Text()), "ExecStartPre=")
			if !ok || line == "" {
				continue
			}
			// systemd's "$$" is a literal "$"; the shell parses the rest of the line.
			if output, err := exec.CommandContext(ctx, "/bin/sh", "-c", strings.ReplaceAll(line, "$$", "$")).CombinedOutput(); err != nil {
				return fmt.Errorf("%s: ExecStartPre: %v: %s", filepath.Base(dropIn), err, output)
			}
		}
	}
	return nil
}

// tunnelAddress waits for the tunnel interface's IPv4 address: the node's
// InternalIP, the only one the site's other members reach it at.
func (m *machine) tunnelAddress(ctx context.Context) (string, error) {
	for waited := false; ; waited = true {
		if address, err := idlerelay.InterfaceAddress(m.cfg.TunnelInterface); err == nil {
			return address, nil
		}
		if !waited {
			slog.Info("waiting for an address", "interface", m.cfg.TunnelInterface)
		}
		if sleep(ctx, time.Second) != nil {
			return "", ctx.Err()
		}
	}
}

// joinResult is what the node keeps of Station API's answer to its admission
// code, in <state>/join.json.
type joinResult struct {
	ClusterID     string                        `json:"cluster_id"`
	NodeName      string                        `json:"node_name"`
	TunnelAddress string                        `json:"tunnel_address"`
	Join          stationidentity.BootstrapJoin `json:"join"`
	Labels        string                        `json:"labels"`
	Taints        string                        `json:"taints"`
}

// join redeems the admission code, as station-bootstrap does, and keeps the
// answer; a node that holds its client certificate reads what it kept. Until
// then each start redeems again: the join token lasts half an hour, and
// Station API gives the same key a fresh one.
func (m *machine) join(ctx context.Context) (joinResult, error) {
	kept := filepath.Join(m.cfg.StateDirectory, "join.json")
	var joined joinResult
	if _, err := os.Stat(filepath.Join(m.cfg.StateDirectory, "pki/kubelet-client-current.pem")); err == nil {
		data, err := os.ReadFile(kept)
		if err != nil {
			return joined, err
		}
		err = json.Unmarshal(data, &joined)
		return joined, err
	}
	if m.cfg.AdmissionCode == "" {
		return joined, fmt.Errorf("the node has no client certificate yet and its config has no admissionCode")
	}
	ca, err := m.stationCA(ctx)
	if err != nil {
		return joined, err
	}
	answer, err := m.redeemAdmission(ctx, ca)
	if err != nil {
		return joined, err
	}
	joined = joinResult{ClusterID: answer.ClusterID, NodeName: answer.NodeName, TunnelAddress: answer.TunnelAddress,
		Join: *answer.Join, Labels: answer.Labels, Taints: answer.Taints}
	return joined, m.writeJoinState(ca, answer.Config, joined)
}

// redeemAdmission asks Station API until the machine is admitted, and checks
// that the code admits this node to its cluster.
func (m *machine) redeemAdmission(ctx context.Context, ca []byte) (answer stationidentity.BootstrapAnswer, err error) {
	key, err := PublicKey(m.cfg)
	if err != nil {
		return answer, err
	}
	request, _ := json.Marshal(map[string]string{"code": m.cfg.AdmissionCode, "public_key": key})
	trusted := x509.NewCertPool()
	trusted.AppendCertsFromPEM(ca)
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trusted, MinVersion: tls.VersionTLS12}}}
	// Station API answers 202 while the machine waits (station-controller, the
	// site's registry cache) and says what for, and 503 or 429 while it cannot
	// answer yet; anything else is a refusal.
	for said := ""; ; sleep(ctx, 2*time.Second) {
		if ctx.Err() != nil {
			return answer, ctx.Err()
		}
		response, err := client.Post(m.cfg.StationAPI+"/v1/bootstrap/redeem", "application/json", bytes.NewReader(request))
		if err != nil {
			slog.Warn("redeem the admission code", "error", err)
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		_ = json.Unmarshal(body, &answer)
		if answer.State == "ready" {
			break
		}
		if !slices.Contains([]int{http.StatusAccepted, http.StatusServiceUnavailable, http.StatusTooManyRequests}, response.StatusCode) {
			return answer, fmt.Errorf("the admission code was refused (%d): %s", response.StatusCode, body)
		}
		if answer.Reason != said {
			said = answer.Reason
			slog.Info("waiting for admission", "reason", said)
		}
	}
	if answer.NodeName != m.cfg.NodeName || answer.ClusterID != m.cfg.ClusterID {
		return answer, fmt.Errorf("the code admits %s in %s, the config names %s in %s", answer.NodeName, answer.ClusterID, m.cfg.NodeName, m.cfg.ClusterID)
	}
	if answer.Join == nil {
		return answer, fmt.Errorf("the code admits %s as a control plane, not as a node that joins one", answer.NodeName)
	}
	slog.Info("admitted", "node", answer.NodeName, "cluster", answer.ClusterID, "tunnelAddress", answer.TunnelAddress)
	return answer, nil
}

// writeJoinState writes what station-bootstrap leaves on a machine: the
// tunnel's document, where the tunnel service asks for the next one, and
// join.json atomically last.
func (m *machine) writeJoinState(ca []byte, config json.RawMessage, joined joinResult) error {
	station := filepath.Join(m.cfg.StateDirectory, "station")
	pointer, _ := json.Marshal(struct {
		URL string `json:"url"`
		CA  string `json:"ca"`
	}{m.cfg.StationAPI, "ca.crt"})
	for path, content := range map[string][]byte{
		filepath.Join(station, "bootstrap.json"):   config,
		filepath.Join(station, "ca.crt"):           ca,
		filepath.Join(station, "station-api.json"): append(pointer, '\n'),
	} {
		if err := os.WriteFile(path, content, 0644); err != nil {
			return err
		}
	}
	kept := filepath.Join(m.cfg.StateDirectory, "join.json")
	record, _ := json.Marshal(joined)
	// Last and whole: a join.json that is there is a join that was completed.
	return replaceFile(kept, record, 0600)
}

// stationCA fetches Station API's CA unverified, until it answers, and takes it
// only if its digest is the configured one.
func (m *machine) stationCA(ctx context.Context) ([]byte, error) {
	unverified := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	for ; ; sleep(ctx, 2*time.Second) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		response, err := unverified.Get(m.cfg.StationAPI + "/v1/bootstrap/ca")
		if err != nil {
			slog.Warn("fetch Station API's CA", "error", err)
			continue
		}
		ca, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK {
			slog.Warn("fetch Station API's CA", "status", response.StatusCode, "error", err)
			continue
		}
		if sum := sha256.Sum256(ca); hex.EncodeToString(sum[:]) != strings.TrimPrefix(m.cfg.StationAPICAHash, "sha256:") {
			return nil, fmt.Errorf("Station API's CA at %s is not the one stationAPICAHash names", m.cfg.StationAPI)
		}
		return ca, nil
	}
}

// PublicKey is the node's WireGuard public key, created with its private key
// in the state directory the first time: what an administrator declares in
// SiteNetwork.spec.nodes before the node can reach Station API.
func PublicKey(cfg Config) (string, error) {
	output, err := exec.Command(filepath.Join(cfg.StateDirectory, "bin/station-gateway"), "--public-key",
		"--key", filepath.Join(cfg.StateDirectory, "wg/private.key")).Output()
	if err != nil {
		return "", fmt.Errorf("station-gateway --public-key: %w", err)
	}
	return strings.TrimSpace(string(output)), nil
}

// sleep waits d or until ctx ends, and says which.
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
