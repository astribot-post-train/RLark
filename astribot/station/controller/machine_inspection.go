package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/sshlogin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// needsInspection: a machine with a problem is looked at again when it is
// asked for anew, not at every sighting; one that waits for another machine
// with its serial to go, for its class's passwords, or for a fault that is not
// its own to pass, at every sighting.
func (r *MachineReconciler) needsInspection(machine *stationv1alpha1.Machine) bool {
	status, admit := &machine.Status, machine.Spec.Admit
	if status.InspectedAt == nil || r.Now().Sub(status.InspectedAt.Time) >= machineInspectEvery {
		return true
	}
	switch status.Problem {
	case "":
		return false
	case stationv1alpha1.MachineDuplicateSerial, stationv1alpha1.MachineAccessUnconfigured,
		stationv1alpha1.MachineHubUnreachable, stationv1alpha1.MachineInspectFailed:
		return true
	}
	return admit != nil && status.InspectedAt.Before(&admit.RequestedAt)
}

// inspect logs in to the machine and says on it what it is; done when the
// pass ends with what it found.
func (r *MachineReconciler) inspect(
	ctx context.Context, machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, ownKey string, factoryKey bool,
) (done bool, result reconcile.Result, err error) {
	status := &machine.Status
	seen, err := r.Inspector.Inspect(ctx, class.Name, MachineAddress{
		Entry: status.Entry.Address, EntryHostKey: status.Entry.HostKeyFingerprint, Via: status.Entry.Via, NodeHostKey: status.NodeHostKeyFingerprint,
	})
	if seen.Serial != "" {
		status.Serial = seen.Serial
	}
	if err != nil {
		result, err := r.inspectionFailed(machine, class, ownKey, err)
		return true, result, err
	}
	now := metav1.NewTime(r.Now())
	status.InspectedAt = &now
	status.NodeHostKeyFingerprint, status.BodySerial = seen.NodeHostKey, seen.BodySerial
	status.Problem, status.Message = "", ""
	return r.settle(ctx, machine, class, seen, factoryKey)
}

// inspectionFailed says on the machine why nobody could log in to it, and when that is tried again.
func (r *MachineReconciler) inspectionFailed(
	machine *stationv1alpha1.Machine, class *stationv1alpha1.NodeClass, ownKey string, err error,
) (reconcile.Result, error) {
	status := &machine.Status
	problem, message := machineProblem(err), fmt.Sprintf("%v; a hub last saw the machine at %s", err, status.Entry.LastSeen.UTC().Format(time.RFC3339))
	// A fault that is not the machine's is said and tried again; the machine has not been looked at. It is
	// said when it starts: a write queues the Machine again at once, past the backoff, and the text of a
	// dial's fault differs at each try.
	if problem == "" || problem == stationv1alpha1.MachineHubUnreachable {
		if problem = cmp.Or(problem, stationv1alpha1.MachineInspectFailed); status.Problem != problem {
			status.Problem, status.Message = problem, message
		}
		return reconcile.Result{}, fmt.Errorf("inspect Machine %s: %w", machine.Name, err)
	}
	// A machine of a node that shows the key its admission records, or
	// its class's factory key (set up anew), is that machine: it is
	// known by the key it shows and looked at again.
	var mismatch *sshlogin.HostKeyMismatchError
	if problem == stationv1alpha1.MachineHostKeyChanged && status.NodeName != "" && errors.As(err, &mismatch) {
		if shown := mismatch.Received; shown == ownKey || slices.Contains(class.Spec.Discovery.HostKeyFingerprints, shown) {
			status.Entry.HostKeyFingerprint, status.InspectedAt = shown, nil
			status.Problem, status.Message = "", ""
			return reconcile.Result{Requeue: true}, nil
		}
	}
	now := metav1.NewTime(r.Now())
	status.Phase, status.InspectedAt = stationv1alpha1.MachineDiscovered, &now
	status.Problem, status.Message = problem, message
	return reconcile.Result{RequeueAfter: machineInspectEvery}, nil
}
