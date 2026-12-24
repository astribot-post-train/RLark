package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
)

const (
	nodeJoinMachineAnnotation          = "station.rlark.io/machine"
	nodeJoinTypeAnnotation             = "station.rlark.io/machine-type"
	NodeJoinModelAnnotation            = "station.rlark.io/machine-model"
	nodeJoinHostKeyAnnotation          = "station.rlark.io/host-key"
	nodeJoinHostKeyAlgorithmAnnotation = "station.rlark.io/host-key-algorithm"
	nodeJoinInstallLabelsAnnotation    = "station.rlark.io/install-labels"
	nodeJoinReasonAnnotation           = "station.rlark.io/join-reason"
	nodeJoinRelayUnavailable           = "RelayUnavailable"
	// nodeJoinServer is the one type of machine joined over SSH.
	nodeJoinServer = "Server"
)

// dialNodeJoinMachine logs in to the join's machine, which must show the host key it was scanned with, or the one the
// request gave, or the one its first login showed. A scanned machine is reached through its site's relay when the
// management plane cannot dial it directly.
func (g *Service) dialNodeJoinMachine(ctx context.Context, j *rlarkv1alpha1.NodeJoin, password, sudoPassword []byte) (provisioning.Machine, string, error) {
	if len(sudoPassword) == 0 {
		sudoPassword = password
	}
	machine, name := joinMachine(j), j.Annotations[nodeJoinMachineAnnotation]
	hostKey, algorithm := joinHostKey(j), j.Annotations[nodeJoinHostKeyAlgorithmAnnotation]
	connected, shown, err := g.provisionDial(ctx, machine, password, sudoPassword, hostKey, algorithm)
	var failure *nodessh.Error
	if name == "" || !errors.As(err, &failure) || failure.Reason != nodessh.Unreachable {
		return connected, shown, err
	}
	// A cancelled login must say so, not that the relay is unavailable.
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	endpoint, token, err := g.machineRelay(ctx, name)
	if err != nil {
		return nil, "", &nodessh.Error{Reason: nodeJoinRelayUnavailable,
			Err: fmt.Errorf("the machine is unreachable directly, and its site relay is unavailable: %v", err)}
	}
	return provisioning.DialMachineRelay(ctx, machine, password, sudoPassword, hostKey, algorithm, endpoint, token)
}

// joinHostKey is the host key the join's machine must show: the one it showed first, or before that the one it was
// scanned with or the request gave.
func joinHostKey(j *rlarkv1alpha1.NodeJoin) string {
	return cmp.Or(j.Status.HostKey, j.Annotations[nodeJoinHostKeyAnnotation])
}

func nodeJoinAnnotations(request createNodeJoinRequest, hostKey string) map[string]string {
	labels, _ := json.Marshal(request.Labels)
	return map[string]string{
		nodeJoinMachineAnnotation:          request.MachineName,
		nodeJoinTypeAnnotation:             nodeJoinServer,
		NodeJoinModelAnnotation:            request.MachineModel,
		nodeJoinHostKeyAnnotation:          hostKey,
		nodeJoinHostKeyAlgorithmAnnotation: request.HostKeyAlgorithm,
		nodeJoinInstallLabelsAnnotation:    string(labels),
		nodeJoinReasonAnnotation:           "SSH",
	}
}
