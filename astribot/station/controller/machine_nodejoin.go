package controller

import (
	"context"
	"fmt"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// projectNodeJoin says on a Server Machine how the NodeJoin the Gateway made for it goes.
func (r *MachineReconciler) projectNodeJoin(ctx context.Context, machine *stationv1alpha1.Machine) error {
	serverAdmission := machine.Spec.Admit != nil && machine.Spec.Admit.Type == stationv1alpha1.MachineCategoryServer
	joins := &rlarkv1alpha1.NodeJoinList{}
	if err := r.Reader.List(ctx, joins, client.MatchingLabels{MachineLabel: machine.Name}); err != nil {
		return fmt.Errorf("list NodeJoins for Machine %s: %w", machine.Name, err)
	}
	clusterID := ""
	if machine.Spec.Admit != nil {
		clusterID = machine.Spec.Admit.ClusterID
	}
	var selected *rlarkv1alpha1.NodeJoin
	for i := range joins.Items {
		join := &joins.Items[i]
		if clusterID != "" && join.Spec.ClusterID != clusterID ||
			machine.Status.NodeName != "" && join.Spec.NodeName != machine.Status.NodeName {
			continue
		}
		if selected != nil {
			machine.Status.Problem, machine.Status.Message = stationv1alpha1.MachineJoinBlocked, "more than one NodeJoin claims this Machine; resolve the conflicting joins"
			machine.Status.NodeJoin = &stationv1alpha1.MachineNodeJoinStatus{Phase: "Conflict", Reason: "MultipleNodeJoins"}
			return nil
		}
		selected = join
	}
	if selected == nil {
		if !serverAdmission {
			machine.Status.Phase = stationv1alpha1.MachineDiscovered
			machine.Status.ClusterID, machine.Status.NodeName = "", ""
			machine.Status.Operation, machine.Status.NodeJoin = "", nil
			machine.Status.Problem, machine.Status.Message = "", ""
			return nil
		}
		machine.Status.Phase = stationv1alpha1.MachineAdmitted
		machine.Status.Problem, machine.Status.Message = stationv1alpha1.MachineJoinNotStarted, "Server admission exists but its NodeJoin has not been created"
		machine.Status.NodeJoin = &stationv1alpha1.MachineNodeJoinStatus{Phase: "Pending", Reason: "JoinNotStarted"}
		return nil
	}
	machine.Status.Operation = selected.Name
	machine.Status.ClusterID = selected.Spec.ClusterID
	machine.Status.NodeName = selected.Spec.NodeName
	projection := &stationv1alpha1.MachineNodeJoinStatus{Phase: string(selected.Status.Phase), Stage: selected.Status.Stage}
	machine.Status.NodeJoin = projection
	switch projection.Phase {
	case "Succeeded":
		machine.Status.Phase = stationv1alpha1.MachineJoined
		machine.Status.Problem, machine.Status.Message = "", ""
	case "Failed", "Blocked":
		machine.Status.Phase = stationv1alpha1.MachineAdmitted
		projection.Reason = "NodeJoinFailed"
		machine.Status.Problem, machine.Status.Message = stationv1alpha1.MachineJoinBlocked, ""
		for _, stage := range selected.Status.Stages {
			if stage.Name == selected.Status.Stage {
				machine.Status.Message = stage.Message[:min(len(stage.Message), 512)] // the field's limit
			}
		}
	default:
		machine.Status.Phase = stationv1alpha1.MachineAdmitted
		machine.Status.Problem, machine.Status.Message = "", ""
	}
	return nil
}

func (r *MachineReconciler) collectCandidate(ctx context.Context, machine *stationv1alpha1.Machine) (reconcile.Result, error) {
	joins := &rlarkv1alpha1.NodeJoinList{}
	if err := r.Reader.List(ctx, joins, client.MatchingLabels{MachineLabel: machine.Name}); err != nil {
		return reconcile.Result{}, fmt.Errorf("check NodeJoins before collecting Machine %s: %w", machine.Name, err)
	}
	if len(joins.Items) != 0 {
		return reconcile.Result{RequeueAfter: time.Hour}, nil
	}
	// A concurrent admission or a fresh sighting must win over collection.
	if err := r.Client.Delete(ctx, machine, client.Preconditions{UID: &machine.UID, ResourceVersion: &machine.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
		return reconcile.Result{}, fmt.Errorf("collect expired Machine %s: %w", machine.Name, err)
	}
	return reconcile.Result{}, nil
}
