package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
)

const (
	nodeJoinMachineAnnotation          = "station.rlark.io/machine"
	nodeJoinHostKeyAnnotation          = "station.rlark.io/host-key"
	nodeJoinHostKeyAlgorithmAnnotation = "station.rlark.io/host-key-algorithm"
	nodeJoinInstallLabelsAnnotation    = "station.rlark.io/install-labels"
	nodeJoinRelayUnavailable           = "RelayUnavailable"
	// nodeJoinServer is the one type of machine joined over SSH.
	nodeJoinServer = "Server"
)

// joinLogin is the machine of a join as it is logged in to.
type joinLogin struct {
	machine rlarkv1alpha1.ClusterProvisionMachine
	// scanned names the Machine discovery recorded, for one that was scanned.
	scanned string
	// hostKey and algorithm are what the machine must show, where they are known.
	hostKey, algorithm string
}

// joinLoginOf is the login of a recorded join. Its machine must show the host key it showed when the join was asked for:
// the annotation has it from the join's first write, the status only from the second.
func joinLoginOf(j *rlarkv1alpha1.NodeJoin) joinLogin {
	machine := j.Spec.Machine
	return joinLogin{
		machine:   rlarkv1alpha1.ClusterProvisionMachine{Address: machine.Address, Port: machine.Port, User: machine.User},
		scanned:   j.Annotations[nodeJoinMachineAnnotation],
		hostKey:   cmp.Or(j.Status.HostKey, j.Annotations[nodeJoinHostKeyAnnotation]),
		algorithm: j.Annotations[nodeJoinHostKeyAlgorithmAnnotation],
	}
}

// String is the account and address logged in to.
func (l joinLogin) String() string {
	return l.machine.User + "@" + net.JoinHostPort(l.machine.Address, strconv.Itoa(int(l.machine.Port)))
}

// dialJoinMachine logs in to a join's machine, and answers the host key it showed. A scanned machine is reached through
// its site's relay when the management plane cannot dial it directly.
func (g *Service) dialJoinMachine(
	ctx context.Context, login joinLogin, password, sudoPassword []byte,
) (provisioning.Machine, string, error) {
	if len(sudoPassword) == 0 {
		sudoPassword = password
	}
	connected, shown, err := g.provisionDial(ctx, login.machine, password, sudoPassword, login.hostKey, login.algorithm)
	var failure *nodessh.Error
	if login.scanned == "" || !errors.As(err, &failure) || failure.Reason != nodessh.Unreachable {
		return connected, shown, err
	}
	// A cancelled login must say so, not that the relay is unavailable.
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	endpoint, token, err := g.machineRelay(ctx, login.scanned)
	if err != nil {
		return nil, "", &nodessh.Error{Reason: nodeJoinRelayUnavailable,
			Err: fmt.Errorf("the machine is unreachable directly, and its site relay is unavailable: %v", err)}
	}
	return provisioning.DialMachineRelay(ctx, login.machine, password, sudoPassword, login.hostKey, login.algorithm, endpoint, token)
}

func nodeJoinAnnotations(request createNodeJoinRequest, hostKey string) map[string]string {
	labels, _ := json.Marshal(request.Labels)
	return map[string]string{
		nodeJoinMachineAnnotation:             request.MachineName,
		rlarkv1alpha1.NodeJoinModelAnnotation: request.MachineModel,
		nodeJoinHostKeyAnnotation:             hostKey,
		nodeJoinHostKeyAlgorithmAnnotation:    request.HostKeyAlgorithm,
		nodeJoinInstallLabelsAnnotation:       string(labels),
	}
}
