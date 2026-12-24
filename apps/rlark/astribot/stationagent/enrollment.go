package stationagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// Enroll registers the node's WireGuard public key under the agent's verified identity, stores the configuration
// computed for it where the gateway container reads it, and answers the enrollment's state. A pending or failed one
// leaves the stored configuration in place: the tunnel never depends on Station API being reachable.
func (a *Agent) Enroll(ctx context.Context) (string, error) {
	identity, err := a.read(a.config.NetworkIdentityFile)
	if err != nil {
		return "", errors.New("the gateway has not published its public key")
	}
	var published nodeapi.GatewayIdentity
	if err := json.Unmarshal(identity, &published); err != nil {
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
	if digest.Hex(answer.Config) != answer.ConfigHash {
		return "", errors.New("network configuration does not match its hash")
	}
	if _, err := nodefile.Store(a.config.NetworkConfigFile, answer.Config, 0644); err != nil {
		return "", err
	}
	return answer.State, nil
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
