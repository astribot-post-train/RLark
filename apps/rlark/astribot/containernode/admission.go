package containernode

import (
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
	"path/filepath"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/atomicfile"
	"github.com/rlinf/rlark/astribot/station/admission"
)

// joinResult is what the node keeps of Station API's answer to its admission
// code, in <state>/join.json.
type joinResult struct {
	ClusterID     string         `json:"cluster_id"`
	NodeName      string         `json:"node_name"`
	TunnelAddress string         `json:"tunnel_address"`
	Join          admission.Join `json:"join"`
	Labels        string         `json:"labels"`
	Taints        string         `json:"taints"`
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
func (m *machine) redeemAdmission(ctx context.Context, ca []byte) (admission.Answer, error) {
	key, err := PublicKey(m.cfg)
	if err != nil {
		return admission.Answer{}, err
	}
	trusted := x509.NewCertPool()
	trusted.AppendCertsFromPEM(ca)
	client := &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trusted, MinVersion: tls.VersionTLS12}},
	}
	said := ""
	answer, err := admission.Redeem(ctx, client, m.cfg.StationAPI, m.cfg.AdmissionCode, key, func(reason string, unanswered error) error {
		if reason == "" {
			slog.Warn("redeem the admission code", "error", unanswered)
		} else if reason != said {
			said = reason
			slog.Info("waiting for admission", "reason", said)
		}
		return nil
	})
	if err != nil {
		return answer, err
	}
	if answer.NodeName != m.cfg.NodeName || answer.ClusterID != m.cfg.ClusterID {
		return answer, fmt.Errorf("the code admits %s in %s, the config names %s in %s",
			answer.NodeName, answer.ClusterID, m.cfg.NodeName, m.cfg.ClusterID)
	}
	if answer.Join == nil {
		return answer, fmt.Errorf("the code admits %s as a control plane, not as a node that joins one", answer.NodeName)
	}
	slog.Info("admitted", "node", answer.NodeName, "cluster", answer.ClusterID, "tunnelAddress", answer.TunnelAddress)
	return answer, nil
}

// writeJoinState writes what station-bootstrap leaves on a machine, then join.json.
func (m *machine) writeJoinState(ca []byte, config json.RawMessage, joined joinResult) error {
	if err := admission.WriteDocument(filepath.Join(m.cfg.StateDirectory, "station"), m.cfg.StationAPI, ca, config); err != nil {
		return err
	}
	record, _ := json.Marshal(joined)
	// Last and whole: a join.json that is there is a join that was completed.
	return atomicfile.Write(filepath.Join(m.cfg.StateDirectory, "join.json"), record, 0600)
}

// stationCA fetches Station API's CA unverified, until it answers, and takes it
// only if its digest is the configured one.
func (m *machine) stationCA(ctx context.Context) ([]byte, error) {
	unverified := &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}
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
