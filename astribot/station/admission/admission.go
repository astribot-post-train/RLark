// Package admission is the one-time code that admits a machine to a cluster:
// what Station API answers it with, and the machine's side, which redeems the
// code and keeps what it is admitted with.
package admission

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const redeemInterval = 2 * time.Second

// Answer is what Station API answers a code with: in the state "ready", what it
// admits the machine with; else why the machine waits or is refused.
type Answer struct {
	State         string          `json:"state"`
	Reason        string          `json:"reason,omitempty"`
	ClusterID     string          `json:"cluster_id,omitempty"`
	NodeName      string          `json:"node_name,omitempty"`
	TunnelAddress string          `json:"tunnel_address,omitempty"`
	Config        json.RawMessage `json:"config,omitempty"`
	// Join is absent when the machine becomes a control plane.
	Join *Join `json:"join,omitempty"`
	// ControlPlane makes the machine its new cluster's control plane instead of a worker.
	ControlPlane *ControlPlane `json:"control_plane,omitempty"`
	Labels       string        `json:"labels,omitempty"`
	Taints       string        `json:"taints,omitempty"`
}

// Join is what a machine joins a cluster with.
type Join struct {
	APIServer  string `json:"api_server"`
	Token      string `json:"token"`
	CACertHash string `json:"ca_cert_hash"`
}

// ControlPlane is what the control plane of a new cluster is made with.
type ControlPlane struct {
	Name          string `json:"name"`
	PodSubnet     string `json:"pod_subnet"`
	ServiceSubnet string `json:"service_subnet"`
}

// Redeem spends the code for the machine's admission, asking until Station API
// admits the machine or refuses the code, ctx ends, or waiting returns an error.
//
// waiting is told of every other outcome. Station API answers 202 while the
// machine waits (for station-controller, or the site's registry cache) and says
// what for: the reason. It answers 503 while the management plane or the
// machine's cluster does not answer and 429 after too many wrong codes: a reason
// and an error. No answer at all is an error without a reason.
func Redeem(
	ctx context.Context, client *http.Client, server, code, publicKey string,
	waiting func(reason string, unanswered error) error,
) (Answer, error) {
	request, _ := json.Marshal(map[string]string{"code": code, "public_key": publicKey})
	for {
		response, err := client.Post(server+"/v1/bootstrap/redeem", "application/json", bytes.NewReader(request))
		var answer Answer
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
			response.Body.Close()
			_ = json.Unmarshal(body, &answer)
			if answer.State == "ready" {
				return answer, nil
			}
			switch response.StatusCode {
			case http.StatusAccepted:
			case http.StatusServiceUnavailable, http.StatusTooManyRequests:
				err = fmt.Errorf("Station API answers %d: %s", response.StatusCode, bytes.TrimSpace(body))
				answer.Reason = err.Error()
			default:
				return answer, fmt.Errorf("the code was refused (%d): %s", response.StatusCode, body)
			}
		}
		if err := waiting(answer.Reason, err); err != nil {
			return answer, err
		}
		select {
		case <-ctx.Done():
			return answer, ctx.Err()
		case <-time.After(redeemInterval):
		}
	}
}

// WriteDocument leaves in directory the tunnel document the machine was
// admitted with, and where the tunnel service asks for the one of now
// (station-gateway, document.go).
func WriteDocument(directory, server string, ca, document []byte) error {
	pointer, _ := json.Marshal(struct {
		URL string `json:"url"`
		CA  string `json:"ca"`
	}{server, "ca.crt"})
	for name, content := range map[string][]byte{
		"bootstrap.json":   document,
		"ca.crt":           ca,
		"station-api.json": append(pointer, '\n'),
	} {
		if err := os.WriteFile(filepath.Join(directory, name), content, 0644); err != nil {
			return err
		}
	}
	return nil
}
