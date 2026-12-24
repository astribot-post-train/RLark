package stationidentity

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
)

// maxUnclassified is how many Machines without a class a site keeps.
const maxUnclassified = 512

// keep writes what was seen of one host on its Machine, creating it if need be; full says the host was left out
// because the site has as many unclassified Machines as it may.
func (x *discoveryIndex) keep(ctx context.Context, machines dynamic.ResourceInterface, host nodeapi.Host, now time.Time) (full bool, err error) {
	if !validHost(host) {
		return false, nil
	}
	class, ip := x.classOf[host.HostKey], net.ParseIP(host.Address)
	name := x.name(host, ip, class)
	if x.reported[name] {
		return false, nil
	}
	var machine *v1alpha1.Machine
	object, err := machines.Get(ctx, name, metav1.GetOptions{})
	switch {
	case err == nil:
		machine = typed[v1alpha1.Machine](object.Object)
		if !x.updates(machine, host, ip, class) {
			return false, nil
		}
	case apierrors.IsNotFound(err):
		if class == "" && !x.keepsUnclassified(host, ip) {
			return false, nil
		}
		if class == "" && x.unclassified >= maxUnclassified {
			return true, nil
		}
		if machine, err = x.create(ctx, machines, name, class); err != nil {
			return false, fmt.Errorf("keep Machine %s: %w", name, err)
		}
	default:
		return false, fmt.Errorf("read Machine %s: %w", name, err)
	}
	if class != "" && unclassifiedMachine(machine) {
		machine.Spec.NodeClass = class
		if object, err = machines.Update(ctx, untyped(machine), metav1.UpdateOptions{}); err != nil {
			return false, fmt.Errorf("classify unadmitted Machine %s: %w", name, err)
		}
		machine = typed[v1alpha1.Machine](object.Object)
	}
	return false, x.see(ctx, machines, machine, host, class, now)
}

// updates says whether what was seen of the host is written on the Machine that has its name.
func (x *discoveryIndex) updates(machine *v1alpha1.Machine, host nodeapi.Host, ip net.IP, class string) bool {
	entry := machine.Status.Entry
	// A machine's entry key is continuity evidence after join, never a class match: such a key is not rediscovered
	// as a generic candidate.
	known := class != "" || entry.HostKeyFingerprint == host.HostKey || x.keepsUnclassified(host, ip)
	discoveredHere := machine.Spec.Site == x.site && machine.Spec.Source == discoverySource
	// Hubs on one network all see its machines. A machine stays with the Hub that reported it first in this scan,
	// so it is not handed between them and looked at anew on every report.
	anotherHubs := entry.Via != x.via && entry.DiscoveryScanID == x.scanID
	return known && discoveredHere && !anotherHubs
}

// create makes the Machine of a host not seen before; one made meanwhile, by another Hub's report, is that Machine.
func (x *discoveryIndex) create(ctx context.Context, machines dynamic.ResourceInterface, name, class string) (*v1alpha1.Machine, error) {
	object, err := machines.Create(ctx, untyped(&v1alpha1.Machine{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Machine"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: identity.StationNamespace},
		Spec:       v1alpha1.MachineSpec{Site: x.site, Source: discoverySource, NodeClass: class},
	}), metav1.CreateOptions{})
	if err == nil && class == "" {
		x.unclassified++
	}
	if apierrors.IsAlreadyExists(err) {
		object, err = machines.Get(ctx, name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, err
	}
	return typed[v1alpha1.Machine](object.Object), nil
}

// see writes what was seen of the host on its Machine's status.
func (x *discoveryIndex) see(
	ctx context.Context, machines dynamic.ResourceInterface, machine *v1alpha1.Machine, host nodeapi.Host, class string, now time.Time,
) error {
	// A machine that shows its class's factory key is written with it: station-controller looks at it by that key,
	// and a machine set up anew is joined again.
	hostKey := host.HostKey
	if key := x.ownKey[[2]string{machine.Status.ClusterID, machine.Status.NodeName}]; key != "" && class == "" {
		hostKey = key
	}
	lastSeen := metav1.NewTime(now)
	entry := v1alpha1.MachineEntry{Address: host.Address, MAC: strings.ToLower(host.MAC), HostKeyFingerprint: hostKey,
		Port: int32(host.Port), HostKeyAlgorithm: host.HostKeyAlgorithm, Banner: host.Banner,
		Via: x.via, LastSeen: &lastSeen, DiscoveryScanID: x.scanID}
	previous := machine.Status.Entry
	moved := previous.Address != entry.Address || previous.Port != entry.Port || previous.Via != entry.Via
	rekeyed := previous.HostKeyFingerprint != entry.HostKeyFingerprint || previous.HostKeyAlgorithm != entry.HostKeyAlgorithm
	if moved || rekeyed {
		machine.Status.InspectedAt = nil // it is looked at anew
	}
	machine.Status.Entry = entry
	if _, err := machines.UpdateStatus(ctx, untyped(machine), metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("write what was seen of Machine %s: %w", machine.Name, err)
	}
	x.reported[machine.Name] = true
	x.addressOfName[machine.Name] = host.Address
	if host.MAC == "" && class == "" {
		x.byHostKey[hostKey] = machine.Name
	}
	return nil
}

// keepsUnclassified says a host no class claims may become a Machine: the site asks for such hosts, the hub saw a
// plain SSH server, and it is on a private network and neither a member nor a joined machine.
func (x *discoveryIndex) keepsUnclassified(host nodeapi.Host, ip net.IP) bool {
	privateNetwork := ip.IsPrivate() || ip.IsLinkLocalUnicast()
	return x.includeUnclassified && host.Unclassified && !x.knownKeys[host.HostKey] && !x.enrolled[host.Address] &&
		privateNetwork && validDiscoverySSH(host)
}
