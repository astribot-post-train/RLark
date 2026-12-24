package stations

import (
	"slices"
	"strconv"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// presentJoin is the join, among the joins by Machine name, of the Machine's present request: the one its status names,
// or, once its node was removed and the status names none, one started for this generation of it. A Machine keeps its
// earlier joins.
func presentJoin(machine *stationv1alpha1.Machine, joins map[string][]*MachineJoin) *MachineJoin {
	ofMachine := joins[machine.Name]
	present := func(join *MachineJoin) bool {
		if machine.Status.Operation != "" {
			return join.Operation == machine.Status.Operation
		}
		return join.Generation == "" || join.Generation == strconv.FormatInt(machine.Generation, 10)
	}
	if i := slices.IndexFunc(ofMachine, present); i >= 0 {
		return ofMachine[i]
	}
	return nil
}

// admissibility says whether an administrator's request for the Machine is being acted on, and whether it can be
// admitted now. A request is acted on from when it is written until the join it starts succeeds or stops;
// station-controller may first read the Machine, and retries a fault that is not the Machine's. One that stands at a
// problem of the Machine's own (a refused password, another key, a taken number) can be made anew, under another class
// or number.
func admissibility(machine *stationv1alpha1.Machine, join *MachineJoin) (joining, admissible bool) {
	joinEnded := join != nil && stationv1alpha1.NodeOperationEnded(join.Phase)
	joining = machine.Spec.Admit != nil && !joinEnded
	switch machine.Status.Phase {
	case stationv1alpha1.MachineDiscovered:
		if requestRefused(machine) {
			return false, true
		}
		return joining, !joining && (inspected(machine.Status) || unrecognised(machine))
	case stationv1alpha1.MachineAdmitted:
		joinStopped := machine.Status.Problem != ""
		return joining, !joining && joinStopped && machine.Status.Serial != ""
	case stationv1alpha1.MachineJoined:
		return false, false
	}
	return joining, false // station-controller has not judged it yet
}

// requestRefused says whether the request for a discovered machine stands at a problem of the machine's own, one that
// station-controller does not retry.
func requestRefused(machine *stationv1alpha1.Machine) bool {
	problem := machine.Status.Problem
	retried := problem == stationv1alpha1.MachineHubUnreachable || problem == stationv1alpha1.MachineInspectFailed
	return machine.Spec.Admit != nil && problem != "" && !retried
}

// inspected says whether the machine's entry device let RLark in and the computer behind it answered.
func inspected(status stationv1alpha1.MachineStatus) bool {
	return status.Problem == "" && status.Serial != "" && !status.InspectedAt.IsZero() && status.NodeHostKeyFingerprint != ""
}

// unrecognised is a scanned machine of no class, which an administrator may admit by the host key it showed.
func unrecognised(machine *stationv1alpha1.Machine) bool {
	spec, entry := machine.Spec, machine.Status.Entry
	return spec.NodeClass == "" && spec.Source == "Discovery" && machine.Status.Problem == "" &&
		entry.Address != "" && entry.HostKeyFingerprint != "" && entry.HostKeyAlgorithm != ""
}
