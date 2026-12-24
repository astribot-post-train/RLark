package controller

import (
	"context"
	"fmt"
	"slices"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func (r *MachineReconciler) nodeJoins(ctx context.Context, machine *stationv1alpha1.Machine) ([]rlarkv1alpha1.NodeJoin, error) {
	joins := &rlarkv1alpha1.NodeJoinList{}
	if err := r.Reader.List(ctx, joins, client.MatchingLabels{stationv1alpha1.MachineLabel: machine.Name}); err != nil {
		return nil, fmt.Errorf("list NodeJoins for Machine %s: %w", machine.Name, err)
	}
	return joins.Items, nil
}

// projectNodeJoin says on a Server Machine how the NodeJoin the Gateway made for it goes.
func (r *MachineReconciler) projectNodeJoin(ctx context.Context, machine *stationv1alpha1.Machine) error {
	status, admit := &machine.Status, machine.Spec.Admit
	joins, err := r.nodeJoins(ctx, machine)
	if err != nil {
		return err
	}
	ofMachine := slices.DeleteFunc(joins, func(join rlarkv1alpha1.NodeJoin) bool {
		otherCluster := admit != nil && join.Spec.ClusterID != admit.ClusterID
		otherNode := status.NodeName != "" && join.Spec.NodeName != status.NodeName
		return otherCluster || otherNode
	})
	switch {
	case len(ofMachine) > 1:
		status.Problem = stationv1alpha1.MachineJoinBlocked
		status.Message = "more than one NodeJoin claims this Machine; resolve the conflicting joins"
		status.NodeJoin = &stationv1alpha1.MachineNodeJoinStatus{Phase: "Conflict", Reason: "MultipleNodeJoins"}
	case len(ofMachine) == 1:
		projectProgress(status, &ofMachine[0])
	case admit != nil && admit.Type == stationv1alpha1.MachineCategoryServer:
		status.Phase = stationv1alpha1.MachineAdmitted
		status.Problem, status.Message = stationv1alpha1.MachineJoinNotStarted, "Server admission exists but its NodeJoin has not been created"
		status.NodeJoin = &stationv1alpha1.MachineNodeJoinStatus{Phase: "Pending", Reason: "JoinNotStarted"}
	default:
		noNode(status)
		status.NodeJoin, status.Problem, status.Message = nil, "", ""
	}
	return nil
}

// projectProgress says how far the machine's one NodeJoin is.
func projectProgress(status *stationv1alpha1.MachineStatus, join *rlarkv1alpha1.NodeJoin) {
	status.Operation, status.ClusterID, status.NodeName = join.Name, join.Spec.ClusterID, join.Spec.NodeName
	status.NodeJoin = &stationv1alpha1.MachineNodeJoinStatus{Phase: string(join.Status.Phase), Stage: join.Status.Stage}
	status.Phase, status.Problem, status.Message = stationv1alpha1.MachineAdmitted, "", ""
	switch status.NodeJoin.Phase {
	case "Succeeded":
		status.Phase = stationv1alpha1.MachineJoined
	case "Failed", "Blocked":
		status.NodeJoin.Reason, status.Problem = "NodeJoinFailed", stationv1alpha1.MachineJoinBlocked
		for _, stage := range join.Status.Stages {
			if stage.Name == join.Status.Stage {
				status.Message = stage.Message[:min(len(stage.Message), 512)] // the field's limit
			}
		}
	}
}

// collectCandidate removes a candidate that expired, unless a NodeJoin is of it.
func (r *MachineReconciler) collectCandidate(ctx context.Context, machine *stationv1alpha1.Machine) (reconcile.Result, error) {
	joins, err := r.nodeJoins(ctx, machine)
	if err != nil {
		return reconcile.Result{}, err
	}
	if len(joins) != 0 {
		return reconcile.Result{RequeueAfter: time.Hour}, nil
	}
	// A concurrent admission or a fresh sighting must win over collection.
	unchanged := client.Preconditions{UID: &machine.UID, ResourceVersion: &machine.ResourceVersion}
	if err := r.Client.Delete(ctx, machine, unchanged); err != nil && !apierrors.IsNotFound(err) {
		return reconcile.Result{}, fmt.Errorf("collect expired Machine %s: %w", machine.Name, err)
	}
	return reconcile.Result{}, nil
}
