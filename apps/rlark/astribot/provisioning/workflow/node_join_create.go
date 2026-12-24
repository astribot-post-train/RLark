package workflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

func (g *Service) createNodeJoin(
	ctx context.Context, request createNodeJoinRequest, actor, namespace string,
) (j *rlarkv1alpha1.NodeJoin, err error) {
	var candidate *stationv1alpha1.Machine
	if request.MachineName != "" {
		if candidate, err = g.scannedCandidate(ctx, &request); err != nil {
			return nil, err
		}
	}
	request.Port = cmp.Or(request.Port, 22)
	run := g.newNodeJoinRun("", namespace, request.Password, request.SudoPassword)
	defer func() {
		if err != nil {
			run.discard()
		}
	}()
	var hostKey string
	if run.machine, hostKey, err = g.loginNodeJoin(ctx, &request, run.password, run.sudoPassword); err != nil {
		return nil, err
	}
	if j, err = g.recordNodeJoin(ctx, actor, request, candidate, hostKey); err != nil {
		return nil, err
	}
	run.name = j.Name
	run.start(ctx, joinStages[0])
	return j, nil
}

// recordNodeJoin writes the NodeJoin of the request, with every stage pending, and claims its scanned Machine.
func (g *Service) recordNodeJoin(
	ctx context.Context, actor string, request createNodeJoinRequest, candidate *stationv1alpha1.Machine, hostKey string,
) (*rlarkv1alpha1.NodeJoin, error) {
	name := NodeJoinName(request.ClusterID, request.NodeName)
	if len(validation.IsDNS1123Subdomain(request.NodeName)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 {
		return nil, &refusal{status: http.StatusBadRequest, reason: "NodeName", message: "node_name must be a DNS subdomain"}
	}
	if err := g.replaceEarlierJoin(ctx, name, request); err != nil {
		return nil, err
	}
	join := &rlarkv1alpha1.NodeJoin{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Labels: map[string]string{nodeJoinClusterLabel: request.ClusterID},
			Annotations: nodeJoinAnnotations(request, hostKey),
		},
		Spec: rlarkv1alpha1.NodeJoinSpec{
			ClusterID: request.ClusterID, NodeName: request.NodeName, RequestedBy: actor,
			Machine: rlarkv1alpha1.NodeJoinMachine{SSHMachine: request.SSHMachine, TunnelEndpoint: request.TunnelEndpoint},
		},
	}
	if candidate != nil {
		if err := g.claimScannedMachine(ctx, candidate, request, join); err != nil {
			return nil, err
		}
	}
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	j, err := client.Create(ctx, join, metav1.CreateOptions{})
	if err != nil {
		_, _ = g.clearNodeJoinMachineAdmission(ctx, join)
		return nil, fmt.Errorf("create node join: %w", err)
	}
	j.Status.StagedRunStatus = newStagedRunStatus(joinStages)
	j.Status.HostKey = hostKey
	written, err := client.UpdateStatus(ctx, j, metav1.UpdateOptions{})
	if err != nil {
		_, _ = g.clearNodeJoinMachineAdmission(ctx, join)
		_ = client.Delete(ctx, name, deleteAsRead(j))
		return nil, fmt.Errorf("write the node join's status: %w", err)
	}
	return written, nil
}

// loginNodeJoin logs in to the request's machine, within a minute, and names its node after its host when the
// request names none. It answers the host key the machine showed.
func (g *Service) loginNodeJoin(
	ctx context.Context, request *createNodeJoinRequest, password, sudoPassword []byte,
) (provisioning.Machine, string, error) {
	login, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	machine, hostKey, err := g.dialJoinMachine(login, joinLogin{scanned: request.MachineName, Login: provisioning.Login{
		Machine: request.SSHMachine, HostKey: request.HostKey, HostKeyAlgorithm: request.HostKeyAlgorithm,
	}}, password, sudoPassword)
	var failure *nodessh.Error
	switch {
	case errors.As(err, &failure):
		return nil, "", &refusal{status: loginRefusedStatus(failure.Reason), reason: failure.Reason, message: failure.Err.Error()}
	case err != nil:
		return nil, "", &refusal{status: http.StatusBadGateway, message: err.Error()}
	case request.NodeName != "":
		return machine, hostKey, nil
	}
	name, err := machine.Run(login, "hostname", nil, nil)
	if request.NodeName = nodeNameOfHost(name); err != nil || request.NodeName == "" {
		_ = machine.Close()
		return nil, "", &refusal{status: http.StatusBadRequest, reason: "NodeName",
			message: fmt.Sprintf("the machine's host name %q is no node name; give one", strings.TrimSpace(name))}
	}
	return machine, hostKey, nil
}

// loginRefusedStatus is the answer to a refused login or sudo: 422 for a password the machine refuses (not 401,
// which would end the console's own login).
func loginRefusedStatus(reason string) int {
	switch reason {
	case nodessh.Unreachable, nodeJoinRelayUnavailable, nodessh.RelayRejected:
		return http.StatusBadGateway
	case nodessh.LoginRejected:
		return http.StatusUnprocessableEntity
	}
	return http.StatusForbidden
}

var notInNodeName = regexp.MustCompile(`[^a-z0-9.-]+`)

// nodeNameOfHost is the node name a machine's host name gives: lower case, what a node name cannot hold made a dash.
func nodeNameOfHost(hostname string) string {
	return strings.Trim(notInNodeName.ReplaceAllString(strings.ToLower(strings.TrimSpace(hostname)), "-"), "-.")
}

// replaceEarlierJoin deletes an earlier join of the node that succeeded, and refuses one that is left or another
// join running on the same machine.
func (g *Service) replaceEarlierJoin(ctx context.Context, name string, request createNodeJoinRequest) error {
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	joins, err := client.List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list node joins: %w", err)
	}
	for _, other := range joins.Items {
		sameMachine := other.Spec.Machine.Address == request.Address && other.Spec.Machine.Port == request.Port
		switch {
		case other.Name == name && other.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded:
			if err := client.Delete(ctx, name, deleteAsRead(&other)); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("delete the earlier join: %w", err)
			}
		case other.Name == name:
			return conflict(fmt.Sprintf("an earlier join of %s is left (%s, at stage %s): retry it, or clear it and start over",
				request.NodeName, other.Status.Phase, other.Status.Stage))
		case other.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning && sameMachine:
			return conflict(fmt.Sprintf("the join %s runs on %s:%d now", other.Name, request.Address, request.Port))
		}
	}
	return nil
}
