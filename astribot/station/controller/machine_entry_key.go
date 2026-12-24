package controller

import (
	"cmp"
	"slices"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// entryKey is what the key a machine's entry device was last seen with says of the machine.
type entryKey int

const (
	entryKeyKnown entryKey = iota
	// entryKeyFactory: the key its class left the factory with: the machine has not joined, or was set up anew.
	entryKeyFactory
	// entryKeyMissed: another than the one it was given when it joined, by which it is to be looked at again.
	entryKeyMissed
	// entryKeyChanged: no class recognises the machine, and it was neither admitted nor joined with this key.
	entryKeyChanged
)

// entryKey judges the key the machine's entry device was last seen with, and answers the one RLark logs in to it by.
//
// A machine whose entry device was given keys of its own when it joined is known by the key its NodeAdmission records,
// whatever key was last written of it; one turned away for showing a key is looked at by that one again. A joined
// machine written with its class's factory key is looked at by that key: set up anew, it shows it.
func (p machinePass) entryKey() (state entryKey, loginKey string) {
	status, ownKey := &p.machine.Status, p.node.ownKey
	seen := status.Entry.HostKeyFingerprint
	isFactorys := p.isFactoryKey(seen)
	joinedWithOwn := status.Phase == stationv1alpha1.MachineJoined && !isFactorys
	turnedAway := status.Problem == stationv1alpha1.MachineHostKeyChanged
	if ownKey != "" && seen != ownKey && (joinedWithOwn || turnedAway) {
		return entryKeyMissed, ownKey
	}
	loginKey = entryLoginKey(p.machine, ownKey)
	switch {
	case seen != loginKey:
		return entryKeyChanged, loginKey
	case isFactorys:
		return entryKeyFactory, loginKey
	}
	return entryKeyKnown, loginKey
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
