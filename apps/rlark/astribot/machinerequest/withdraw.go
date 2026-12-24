package machinerequest

import (
	"context"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// Withdraw takes a join or change of hands that stopped back. The request goes first, so the stopped NodeOperation
// cannot start again; then the operation. A machine that is a node stays one, held as its NodeAdmission says; another
// is a found machine to admit again.
func (s Service) Withdraw(ctx context.Context, name, actor string) *refuse.Refusal {
	found, err := typedobject.Get[stationv1alpha1.Machine](ctx, s.Machines, name)
	if err != nil {
		return machineLookupRefusal(err)
	}
	withdrawal, err := changeSpec(ctx, s.Machines, &found, func(machine *stationv1alpha1.Machine) decision[*stationv1alpha1.NodeOperation] {
		operation, refused := s.stoppedJoin(ctx, machine)
		return decision[*stationv1alpha1.NodeOperation]{change: map[string]any{"admit": nil}, refused: refused, found: operation}
	})
	if withdrawal.refused != nil {
		return withdrawal.refused
	}
	if err != nil {
		return refuse.New(http.StatusConflict, "MACHINE_CHANGED", "machine changed while its join was being withdrawn; try again")
	}
	if operation := withdrawal.found; operation != nil {
		asRead := metav1.DeleteOptions{Preconditions: metav1.NewUIDPreconditions(string(operation.UID))}
		if refused := operationDeleteRefusal(s.Operations(operation.Namespace).Delete(ctx, operation.Name, asRead)); refused != nil {
			return refused
		}
	}
	log.FromContext(ctx).WithName("audit").Info("machine", "action", "withdraw-join", "actor", actor,
		"machine", name, "operation", withdrawal.machine.Status.Operation)
	return nil
}

func operationDeleteRefusal(err error) *refuse.Refusal {
	return refuse.Delete(err, "NODE_OPERATION_DELETE_FAILED", "node operation delete failed")
}

// stoppedJoin is the stopped NodeOperation the Machine's status names, nil once that is gone. A join that did not
// stop, or that is not withdrawn here, is refused.
func (s Service) stoppedJoin(ctx context.Context, machine *stationv1alpha1.Machine) (*stationv1alpha1.NodeOperation, *refuse.Refusal) {
	if machine.Status.Phase != stationv1alpha1.MachineAdmitted || machine.Status.Operation == "" {
		return nil, refuse.New(http.StatusConflict, "MACHINE_JOIN_NOT_STOPPED", "the machine has no stopped join to withdraw")
	}
	// Then status.operation names a NodeJoin, whose own clear also takes the admission back. Once that NodeJoin is gone
	// (its node was removed), only a withdrawal still can.
	if machine.Status.NodeJoin != nil {
		_, err := s.NodeJoins.Get(ctx, machine.Status.Operation, metav1.GetOptions{})
		if err == nil {
			return nil, refuse.New(http.StatusConflict, "MACHINE_JOINS_OVER_SSH",
				"the machine joins over SSH: clear its join "+machine.Status.Operation+" instead")
		}
		if !apierrors.IsNotFound(err) {
			return nil, errNodeJoinLookup
		}
	}
	namespace, refused := s.AgentNamespace(ctx, machine.Status.ClusterID)
	if refused != nil {
		return nil, refused
	}
	operation, err := typedobject.Get[stationv1alpha1.NodeOperation](ctx, s.Operations(namespace), machine.Status.Operation)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errOperationLookup
	}
	if !stationv1alpha1.NodeOperationStopped(operation.Status.Phase) {
		return nil, refuse.New(http.StatusConflict, "MACHINE_JOIN_NOT_STOPPED", "the join is under way: let it stop first")
	}
	return &operation, nil
}

// Forget deletes a Machine that is not a node and whose join is not under way (one gone for good, or one to admit
// afresh), with its joins: a Machine found anew counts its generations from 1, and a join left of the same name would
// read as its own, already spent.
func (s Service) Forget(ctx context.Context, name, actor string) *refuse.Refusal {
	machine, err := s.Machines.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return machineLookupRefusal(err)
	}
	joins, err := s.Joins(ctx)
	if err != nil {
		return errOperationLookup
	}
	view := stations.MachineView(machine, joins, nil)
	if view.Phase == string(stationv1alpha1.MachineJoined) || view.Joining {
		return refuse.New(http.StatusConflict, "MACHINE_IN_USE",
			"the machine is a node or its join is under way: remove the node or let the join stop first")
	}
	operations, nodeJoins, refused := s.deleteJoins(ctx, name)
	if refused != nil {
		return refused
	}
	asRead := metav1.DeleteOptions{Preconditions: metav1.NewUIDPreconditions(string(machine.GetUID()))}
	err = s.Machines.Delete(ctx, name, asRead)
	if refused := refuse.Delete(err, "MACHINE_DELETE_FAILED", "machine delete failed"); refused != nil {
		return refused
	}
	log.FromContext(ctx).WithName("audit").Info("machine", "action", "forget", "actor", actor,
		"machine", name, "phase", view.Phase, "problem", view.Problem, "operations", operations, "nodeJoins", nodeJoins)
	return nil
}

// deleteJoins deletes the NodeOperations and NodeJoins that joined the Machine and counts them.
func (s Service) deleteJoins(ctx context.Context, machine string) (operations, nodeJoins int, refused *refuse.Refusal) {
	selector := metav1.ListOptions{LabelSelector: stationv1alpha1.MachineLabel + "=" + machine}
	operationList, err := s.Operations("").List(ctx, selector)
	if err != nil {
		return 0, 0, errOperationLookup
	}
	for _, operation := range operationList.Items {
		err := s.Operations(operation.GetNamespace()).Delete(ctx, operation.GetName(), metav1.DeleteOptions{})
		if refused := operationDeleteRefusal(err); refused != nil {
			return 0, 0, refused
		}
	}
	joinList, err := s.NodeJoins.List(ctx, selector)
	if err != nil {
		return 0, 0, errNodeJoinLookup
	}
	for _, join := range joinList.Items {
		err := s.NodeJoins.Delete(ctx, join.Name, metav1.DeleteOptions{})
		if refused := refuse.Delete(err, "NODE_JOIN_DELETE_FAILED", "node join delete failed"); refused != nil {
			return 0, 0, refused
		}
	}
	return len(operationList.Items), len(joinList.Items), nil
}
