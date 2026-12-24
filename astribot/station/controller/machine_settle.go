package controller

import (
	"context"
	"fmt"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// A machine no scan has numbered is on the network now if it was seen this recently.
const machinePresent = 5 * time.Minute

// settle places a machine that has just been inspected among the others:
// one machine per serial, a machine that is a node already is that node, and
// one that is none can be admitted.
func (p machinePass) settle(ctx context.Context, seen MachineInspection) (reconcile.Result, error) {
	status := &p.machine.Status
	others, err := listRecords(ctx, p.Reader, "Machines", &stationv1alpha1.MachineList{}, client.InNamespace(p.machine.Namespace))
	if err != nil {
		return reconcile.Result{}, err
	}
	for i := range others.Items {
		other := &others.Items[i]
		if other.Name == p.machine.Name || other.Status.Serial != status.Serial {
			continue
		}
		if p.bothPresent(other) {
			if listedBefore(other, p.machine) {
				status.Phase = stationv1alpha1.MachineDiscovered
				status.Problem, status.Message = stationv1alpha1.MachineDuplicateSerial, "Machine "+other.Name+" reports the same serial"
				return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
			}
			continue
		}
		if isMovedMachine(other, p.machine, seen) {
			return reconcile.Result{}, p.moveMachine(ctx, other, seen)
		}
		// The same machine, seen before through another device or address.
		if err := deleteRecord(ctx, p.Client, "remove Machine "+other.Name+", which "+p.machine.Name+" is now", other); err != nil {
			return reconcile.Result{}, err
		}
	}
	return p.settleNode(ctx, seen)
}

// bothPresent: the other machine is on the network beside this one: the scan that saw this one saw it too.
func (p machinePass) bothPresent(other *stationv1alpha1.Machine) bool {
	scan, entry := p.machine.Status.Entry.DiscoveryScanID, &other.Status.Entry
	if scan != "" {
		return entry.DiscoveryScanID == scan
	}
	return entry.LastSeen != nil && p.Now().Sub(entry.LastSeen.Time) < machinePresent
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
func (p machinePass) moveMachine(ctx context.Context, known *stationv1alpha1.Machine, seen MachineInspection) error {
	sighting := p.machine
	what := "move Machine " + known.Name + " to " + sighting.Status.Entry.Address
	if err := patchStatus(ctx, p.Client, what, known, func() {
		known.Status.Entry = sighting.Status.Entry
		known.Status.InspectedAt = sighting.Status.InspectedAt
		known.Status.NodeHostKeyFingerprint = seen.NodeHostKey
		known.Status.BodySerial = seen.BodySerial
		if known.Status.Problem == stationv1alpha1.MachineEntryUnreachable {
			known.Status.Problem, known.Status.Message = "", ""
		}
	}, client.MergeFromWithOptimisticLock{}); err != nil {
		return err
	}
	return deleteRecord(ctx, p.Client, "remove duplicate sighting "+sighting.Name+" of Machine "+known.Name, sighting)
}

// settleNode binds a machine that says it is a node to that node's
// NodeAdmission, which has to be of its serial or of none yet.
func (p machinePass) settleNode(ctx context.Context, seen MachineInspection) (reconcile.Result, error) {
	status := &p.machine.Status
	if seen.NodeName == "" {
		noNode(status)
		return p.admit(ctx)
	}
	admissions, err := listRecords(ctx, p.Reader, "NodeAdmissions", &stationv1alpha1.NodeAdmissionList{})
	if err != nil {
		return reconcile.Result{}, err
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
			return p.admit(ctx)
		}
		if admission.Spec.Serial == "" {
			admission.Spec.Serial = status.Serial
			if err := p.Client.Update(ctx, admission); err != nil {
				return reconcile.Result{}, fmt.Errorf("bind NodeAdmission %s to serial %s: %w", admission.Name, status.Serial, err)
			}
		}
		status.ClusterID, status.NodeName = admission.Spec.ClusterID, admission.Name
		if !p.showsFactoryKey() || !p.class.Spec.Access.Entry.RotateHostKey {
			status.Phase = stationv1alpha1.MachineJoined
			return reconcile.Result{}, nil
		}
		// A node whose entry device still shows the factory's key: the join
		// finds it joined and gives the device keys of its own.
		return reconcile.Result{}, p.startJoin(ctx, admission.Namespace, "station-controller")
	}
	status.Phase, status.Problem = stationv1alpha1.MachineDiscovered, stationv1alpha1.MachineAlreadyNode
	status.Message = "the machine is node " + seen.NodeName + ", which has no admission for this serial"
	return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
}
