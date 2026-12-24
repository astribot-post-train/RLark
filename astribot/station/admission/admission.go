// Package admission is a machine's side of the one-time code that admits it to
// a cluster: it redeems the code at Station API and keeps what it is admitted with.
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

// Answer is what Station API admits a machine with (apps/rlark/astribot/stationidentity, BootstrapAnswer).
type Answer struct {
	State         string          `json:"state"`
	Reason        string          `json:"reason"`
	ClusterID     string          `json:"cluster_id"`
	NodeName      string          `json:"node_name"`
	TunnelAddress string          `json:"tunnel_address"`
	Config        json.RawMessage `json:"config"`
	// Join is absent when the machine becomes a control plane.
	Join *Join `json:"join"`
	// ControlPlane makes the machine its new cluster's control plane instead of a worker.
	ControlPlane *ControlPlane `json:"control_plane"`
	Labels       string        `json:"labels"`
	Taints       string        `json:"taints"`
	// The node's volumes, "NAME=SIZE:PATH,..." (lib.sh, volumes).
	Volumes string `json:"volumes"`
}

// Join is what a machine joins a cluster with.
type Join struct {
	APIServer  string `json:"api_server"`
	Token      string `json:"token"`
	CACertHash string `json:"ca_cert_hash"`
}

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
func Redeem(ctx context.Context, client *http.Client, server, code, publicKey string, waiting func(reason string, unanswered error) error) (Answer, error) {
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
