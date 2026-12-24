package controller

import (
	"cmp"
	"slices"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// returnToOwnKey has a machine whose entry device was given keys of its own when it joined looked at by the key its
// NodeAdmission records again, whatever key was last written of it, once it joined or was turned away for showing a
// key. A joined machine written with its class's factory key keeps that one: set up anew, it shows it.
func (p machinePass) returnToOwnKey() {
	status, ownKey := &p.machine.Status, p.node.ownKey
	seen := status.Entry.HostKeyFingerprint
	joinedWithOwn := status.Phase == stationv1alpha1.MachineJoined && !p.isFactoryKey(seen)
	turnedAway := status.Problem == stationv1alpha1.MachineHostKeyChanged
	if ownKey != "" && seen != ownKey && (joinedWithOwn || turnedAway) {
		status.Entry.HostKeyFingerprint, status.InspectedAt = ownKey, nil
	}
}

// entryLoginKey is the key RLark logs in to a machine's entry device by: the
// one it was seen with, unless no class recognises it. Such a machine is
// logged in to only by the key it was admitted with or was given when it
// joined, whatever a scan has seen at its hardware address since.
func entryLoginKey(machine *stationv1alpha1.Machine, ownKey string) string {
	seen, admit := machine.Status.Entry.HostKeyFingerprint, machine.Spec.Admit
	if admit == nil || admit.HostKeyFingerprint == "" || seen == admit.HostKeyFingerprint || seen == ownKey {
		return seen
	}
	return cmp.Or(ownKey, admit.HostKeyFingerprint)
}

// isFactoryKey says whether machines of the class leave the factory with the key.
func (p machinePass) isFactoryKey(key string) bool {
	return slices.Contains(p.class.Spec.Discovery.HostKeyFingerprints, key)
}
