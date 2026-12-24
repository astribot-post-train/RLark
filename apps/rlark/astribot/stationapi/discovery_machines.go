package stationapi

import (
	"fmt"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// discoverySource is the source (Machine spec.source) of a Machine kept for a host a hub reported.
const discoverySource = "Discovery"

// siteMachines is the site's Machines by what a reported host is known by; the hosts already kept of the report are in
// it.
type siteMachines struct {
	site string
	// unclassified counts the Machines without a class.
	unclassified int
	// A machine with a host key of its own (an unclassified SSH host or a joined robot whose entry key was rotated) is
	// known by that key across subnets and lease changes. A routed machine showing a shared class factory key is matched
	// at its current address until station-controller reads its serial and x86 host key.
	byHostKey, byRoutedAddress map[string]string
	addressOf                  map[string]string
}

func newSiteMachines(site string, machines []v1alpha1.Machine, classOf map[string]string) *siteMachines {
	known := &siteMachines{site: site, byHostKey: map[string]string{}, byRoutedAddress: map[string]string{}, addressOf: map[string]string{}}
	for i := range machines {
		machine := &machines[i]
		if machine.Spec.Site != site {
			continue
		}
		if unclassifiedMachine(machine) {
			known.unclassified++
		}
		if machine.Spec.Source != discoverySource {
			continue
		}
		entry, joined := machine.Status.Entry, machine.Status.NodeName != ""
		known.addressOf[machine.Name] = entry.Address
		if entry.MAC != "" {
			continue
		}
		factoryKey := classOf[entry.HostKeyFingerprint] != ""
		if !factoryKey {
			nameMachine(known.byHostKey, entry.HostKeyFingerprint, machine.Name, joined)
		}
		nameMachine(known.byRoutedAddress, entry.Address, machine.Name, joined)
	}
	return known
}

// nameMachine names the machine of a key, if it has one: the first one found, or else a joined one.
func nameMachine(names map[string]string, key, name string, joined bool) {
	if key != "" && (names[key] == "" || joined) {
		names[key] = name
	}
}

// unclassifiedMachine says the Machine has no class and no admission and has not been looked at beyond its discovery.
func unclassifiedMachine(machine *v1alpha1.Machine) bool {
	phase := machine.Status.Phase
	return machine.Spec.NodeClass == "" && machine.Spec.Admit == nil && (phase == "" || phase == v1alpha1.MachineDiscovered)
}

// nameOf is the Machine a host is kept as. On the hub's own network a machine is known by its hardware address; behind a
// router, by its SSH host key fingerprint (or by its address while its entry device shares a class's factory key).
func (m *siteMachines) nameOf(host discoveredHost) string {
	switch {
	case host.MAC != "":
		return m.site + "-" + strings.ReplaceAll(strings.ToLower(host.MAC), ":", "")
	case m.byHostKey[host.HostKey] != "":
		return m.byHostKey[host.HostKey]
	case host.class == "":
		return hostKeyMachineName(m.site, host.HostKey)
	case m.byRoutedAddress[host.Address] != "":
		return m.byRoutedAddress[host.Address]
	}
	base := fmt.Sprintf("%s-ip%x", m.site, []byte(host.ip.To4()))
	name := base
	for suffix := 2; m.addressOf[name] != "" && m.addressOf[name] != host.Address; suffix++ {
		name = fmt.Sprintf("%s-%d", base, suffix)
	}
	return name
}

func hostKeyMachineName(site, fingerprint string) string {
	return site + "-hk" + stationidentity.HexDigest([]byte(fingerprint))[:12]
}
