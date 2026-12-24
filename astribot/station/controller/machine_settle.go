package controller

import (
	"context"
	"fmt"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// A machine no scan has numbered is on the network now if it was seen this recently.
const machinePresent = 5 * time.Minute

// settle places a machine that has just been inspected among the others:
// one machine per serial, and a machine that is a node already is that node.
func (r *MachineReconciler) settle(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, seen MachineInspection, factoryKey bool,
) (done bool, result reconcile.Result, err error) {
	status := &machine.Status
	others := &stationv1alpha1.MachineList{}
	if err := r.Reader.List(ctx, others, client.InNamespace(machine.Namespace)); err != nil {
		return true, reconcile.Result{}, fmt.Errorf("list Machines: %w", err)
	}
	for i := range others.Items {
		other := &others.Items[i]
		if other.Name == machine.Name || other.Status.Serial != status.Serial {
			continue
		}
		if r.bothPresent(machine, other) {
			if listedBefore(other, machine) {
				status.Phase = stationv1alpha1.MachineDiscovered
				status.Problem, status.Message = stationv1alpha1.MachineDuplicateSerial, "Machine "+other.Name+" reports the same serial"
				return true, reconcile.Result{RequeueAfter: machineInspectEvery}, nil
			}
			continue
		}
		if isMovedMachine(other, machine, seen) {
			return true, reconcile.Result{}, r.moveMachine(ctx, other, machine, seen)
		}
		// The same machine, seen before through another device or address.
		if err := r.Client.Delete(ctx, other); err != nil && !apierrors.IsNotFound(err) {
			return true, reconcile.Result{}, fmt.Errorf("remove Machine %s, which %s is now: %w", other.Name, machine.Name, err)
		}
	}
	return r.settleNode(ctx, machine, class, seen, factoryKey)
}

// bothPresent: the other machine is on the network beside this one: the scan that saw this one saw it too.
func (r *MachineReconciler) bothPresent(machine, other *stationv1alpha1.Machine) bool {
	scan, entry := machine.Status.Entry.DiscoveryScanID, &other.Status.Entry
	if scan != "" {
		return entry.DiscoveryScanID == scan
	}
	return entry.LastSeen != nil && r.Now().Sub(entry.LastSeen.Time) < machinePresent
}

func listedBefore(a, b *stationv1alpha1.Machine) bool {
	if a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.Name < b.Name
	}
	return a.CreationTimestamp.Before(&b.CreationTimestamp)
}

// isMovedMachine: a sighting nobody admitted is of a machine that was admitted or has joined, by the computer behind it.
func isMovedMachine(known, sighting *stationv1alpha1.Machine, seen MachineInspection) bool {
	admitted := func(machine *stationv1alpha1.Machine) bool {
		return machine.Spec.Admit != nil || machine.Status.NodeName != ""
	}
	sameComputer := known.Status.NodeHostKeyFingerprint == "" || known.Status.NodeHostKeyFingerprint == seen.NodeHostKey
	return admitted(known) && !admitted(sighting) && sameComputer
}

// moveMachine: an admitted or joined machine seen at a new routed address keeps its own
// Machine record (and holder/admission) and takes the new entry address; the sighting's record goes.
func (r *MachineReconciler) moveMachine(ctx context.Context, known, sighting *stationv1alpha1.Machine, seen MachineInspection) error {
	before := known.DeepCopy()
	known.Status.Entry = sighting.Status.Entry
	known.Status.InspectedAt = sighting.Status.InspectedAt
	known.Status.NodeHostKeyFingerprint = seen.NodeHostKey
	known.Status.BodySerial = seen.BodySerial
	if known.Status.Problem == stationv1alpha1.MachineEntryUnreachable {
		known.Status.Problem, known.Status.Message = "", ""
	}
	if err := r.Client.Status().Patch(ctx, known, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("move Machine %s to %s: %w", known.Name, sighting.Status.Entry.Address, err)
	}
	if err := r.Client.Delete(ctx, sighting); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("remove duplicate sighting %s of Machine %s: %w", sighting.Name, known.Name, err)
	}
	return nil
}

// settleNode binds a machine that says it is a node to that node's
// NodeAdmission, which has to be of its serial or of none yet.
func (r *MachineReconciler) settleNode(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, seen MachineInspection, factoryKey bool,
) (done bool, result reconcile.Result, err error) {
	status := &machine.Status
	if seen.NodeName == "" {
		noNode(status)
		return false, reconcile.Result{}, nil
	}
	admissions := &stationv1alpha1.NodeAdmissionList{}
	if err := r.Reader.List(ctx, admissions); err != nil {
		return true, reconcile.Result{}, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	for i := range admissions.Items {
		admission := &admissions.Items[i]
		ofAnotherMachine := admission.Spec.Serial != "" && admission.Spec.Serial != status.Serial
		if admission.Name != seen.NodeName || ofAnotherMachine {
			continue
		}
		// The node was removed while the machine could not be reached. What
		// the machine kept of it goes when it is admitted again.
		if AdmissionNodeRemoved(admission) {
			noNode(status)
			return false, reconcile.Result{}, nil
		}
		if admission.Spec.Serial == "" {
			admission.Spec.Serial = status.Serial
			if err := r.Client.Update(ctx, admission); err != nil {
				return true, reconcile.Result{}, fmt.Errorf("bind NodeAdmission %s to serial %s: %w", admission.Name, status.Serial, err)
			}
		}
		status.ClusterID, status.NodeName = admission.Spec.ClusterID, admission.Name
		if !factoryKey || !class.Spec.Access.Entry.RotateHostKey {
			status.Phase = stationv1alpha1.MachineJoined
			return true, reconcile.Result{}, nil
		}
		// A node whose entry device still shows the factory's key: the join
		// finds it joined and gives the device keys of its own.
		err := r.startJoin(ctx, machine, class, admission.Namespace, "station-controller")
		return true, reconcile.Result{}, err
	}
	status.Phase, status.Problem = stationv1alpha1.MachineDiscovered, stationv1alpha1.MachineAlreadyNode
	status.Message = "the machine is node " + seen.NodeName + ", which has no admission for this serial"
	return true, reconcile.Result{RequeueAfter: machineInspectEvery}, nil
}
