package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
)

const (
	nodeJoinHostKeyAnnotation          = "station.rlark.io/host-key"
	nodeJoinHostKeyAlgorithmAnnotation = "station.rlark.io/host-key-algorithm"
	nodeJoinInstallLabelsAnnotation    = "station.rlark.io/install-labels"
	nodeJoinRelayUnavailable           = "RelayUnavailable"
)

// joinLogin is the machine of a join as it is logged in to.
type joinLogin struct {
	provisioning.Login
	// scanned names the Machine discovery recorded, for one that was scanned.
	scanned string
}

// joinLoginOf is the login of a recorded join. Its machine must show the host key it showed when the join was asked for:
// the annotation has it from the join's first write, the status only from the second.
func joinLoginOf(j *rlarkv1alpha1.NodeJoin) joinLogin {
	machine := j.Spec.Machine
	return joinLogin{scanned: j.Labels[stationv1alpha1.MachineLabel], Login: provisioning.Login{
		Machine:          rlarkv1alpha1.ClusterProvisionMachine{Address: machine.Address, Port: machine.Port, User: machine.User},
		HostKey:          cmp.Or(j.Status.HostKey, j.Annotations[nodeJoinHostKeyAnnotation]),
		HostKeyAlgorithm: j.Annotations[nodeJoinHostKeyAlgorithmAnnotation],
	}}
}

// String is the account and address logged in to.
func (l joinLogin) String() string {
	return l.Machine.User + "@" + net.JoinHostPort(l.Machine.Address, strconv.Itoa(int(l.Machine.Port)))
}

// dialJoinMachine logs in to a join's machine, and answers the host key it showed. A scanned machine is reached through
// its site's relay when the management plane cannot dial it directly.
func (g *Service) dialJoinMachine(
	ctx context.Context, login joinLogin, password, sudoPassword []byte,
) (provisioning.Machine, string, error) {
	login.Password, login.SudoPassword = password, sudoPassword
	if len(sudoPassword) == 0 {
		login.SudoPassword = password
	}
	connected, shown, err := g.provisionDial(ctx, login.Login)
	var failure *nodessh.Error
	if login.scanned == "" || !errors.As(err, &failure) || failure.Reason != nodessh.Unreachable {
		return connected, shown, err
	}
	// A cancelled login must say so, not that the relay is unavailable.
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	relay, err := g.machineRelay(ctx, login.scanned)
	if err != nil {
		return nil, "", &nodessh.Error{Reason: nodeJoinRelayUnavailable,
			Err: fmt.Errorf("the machine is unreachable directly, and its site relay is unavailable: %v", err)}
	}
	return provisioning.DialMachineRelay(ctx, login.Login, relay)
}

// dialRecordedJoin logs in to the machine of a recorded join.
func (g *Service) dialRecordedJoin(
	ctx context.Context, j *rlarkv1alpha1.NodeJoin, password, sudoPassword []byte,
) (provisioning.Machine, error) {
	machine, _, err := g.dialJoinMachine(ctx, joinLoginOf(j), password, sudoPassword)
	if err != nil {
		return nil, fmt.Errorf("log in to %s@%s: %w", j.Spec.Machine.User, j.Spec.Machine.Address, err)
	}
	return machine, nil
}

func nodeJoinAnnotations(request createNodeJoinRequest, hostKey string) map[string]string {
	labels, _ := json.Marshal(request.Labels)
	return map[string]string{
		rlarkv1alpha1.NodeJoinModelAnnotation: request.MachineModel,
		nodeJoinHostKeyAnnotation:             hostKey,
		nodeJoinHostKeyAlgorithmAnnotation:    request.HostKeyAlgorithm,
		nodeJoinInstallLabelsAnnotation:       string(labels),
	}
}
