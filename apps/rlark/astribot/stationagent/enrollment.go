package stationagent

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

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

// Enroll registers the node's WireGuard public key under the agent's verified identity, stores the configuration
// computed for it where the gateway container reads it, and answers the enrollment's state. A pending or failed one
// leaves the stored configuration in place: the tunnel never depends on Station API being reachable.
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
	request := stationidentity.NetworkEnrollmentRequest{ClusterID: a.config.ClusterID, PublicKey: published.PublicKey}
	if address := a.localAddress(); address != "" {
		request.Addresses = []string{address}
	}
	body, _ := json.Marshal(request)
	status, data, err := a.post(ctx, "/v1/network/enrollments", body)
	if err != nil {
		return "", err
	}
	if status == http.StatusConflict {
		return stationidentity.EnrollmentPending, nil
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("Station API rejected network enrollment with HTTP %d", status)
	}
	var answer stationidentity.NetworkEnrollmentAnswer
	if err := json.Unmarshal(data, &answer); err != nil {
		return "", errors.New("decode network enrollment answer")
	}
	if answer.State != stationidentity.EnrollmentEnrolled {
		return answer.State, nil
	}
	// The hash was taken of the document when it was computed: other bytes than those stay off the tunnel.
	if stationidentity.HexDigest(answer.Config) != answer.ConfigHash {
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
