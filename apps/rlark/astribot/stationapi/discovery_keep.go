package stationapi

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	stationnetwork "github.com/rlinf/rlark/astribot/station/network"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
)

// maxUnclassified is how many Machines without a class a site keeps.
const maxUnclassified = 512

var (
	// unicastMAC takes no group address: the lowest bit of the first byte marks one.
	unicastMAC     = regexp.MustCompile(`^[0-9a-fA-F][02468aceACE](:[0-9a-fA-F]{2}){5}$`)
	hostKeyPattern = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
)

// discoveredHost is a valid host of a hub's report with the NodeClass whose factory host key it shows, "" for none.
type discoveredHost struct {
	nodeapi.Host
	ip    net.IP
	class string
}

// validHost says one reported host is well formed: an IPv4 address, an SSH host key fingerprint and, on the hub's
// own network, a unicast hardware address.
func validHost(host nodeapi.Host) bool {
	reachable := stationidentity.IsIPv4(host.Address) && host.Port >= 1 && host.Port <= 65535
	ssh := hostKeyPattern.MatchString(host.HostKey) && len(host.HostKeyAlgorithm) <= 64 && len(host.Banner) <= 200
	return reachable && ssh && (host.MAC == "" || unicastMAC.MatchString(host.MAC))
}

// discoveryReport keeps the hosts one hub's report names as Machines.
type discoveryReport struct {
	// via is the discovery relay of the hub, through which its hosts are reached.
	site, via, scanID   string
	includeUnclassified bool
	now                 time.Time
	knowledge           siteKnowledge
	store               dynamic.ResourceInterface

	// What changes as the hosts are kept: the site's Machines, and the names of those this report has written.
	machines *siteMachines
	written  map[string]bool
}

// newDiscoveryReport reads what the site of the scan's hub knows.
func (d discoveryScans) newDiscoveryReport(ctx context.Context, scan *pendingScan) (*discoveryReport, error) {
	hub := scan.hub.Status
	knowledge, err := readSiteKnowledge(ctx, d.Client, hub.Site)
	if err != nil {
		return nil, err
	}
	store := d.Client.Resource(stationidentity.MachineGVR).Namespace(identity.StationNamespace)
	machines, err := typedobject.ListAll[v1alpha1.Machine](ctx, store, "Machines")
	if err != nil {
		return nil, err
	}
	return &discoveryReport{
		site: hub.Site, via: net.JoinHostPort(hub.TunnelAddress, strconv.Itoa(stationnetwork.DiscoveryRelayPort)),
		scanID: scan.ID, includeUnclassified: scan.discovery.IncludeUnclassified, now: d.Now(),
		knowledge: knowledge, store: store,
		machines: newSiteMachines(hub.Site, machines, knowledge.classOf), written: map[string]bool{},
	}, nil
}

// keep writes what was seen of one host on its Machine, creating it if need be; full says the host was left out
// because the site has as many unclassified Machines as it may.
func (r *discoveryReport) keep(ctx context.Context, reported nodeapi.Host) (full bool, err error) {
	if !validHost(reported) {
		return false, nil
	}
	host := discoveredHost{Host: reported, ip: net.ParseIP(reported.Address), class: r.knowledge.classOf[reported.HostKey]}
	name := r.machines.nameOf(host)
	if r.written[name] {
		return false, nil
	}
	machine, full, err := r.machineOf(ctx, name, host)
	if machine == nil || err != nil {
		return full, err
	}
	if host.class != "" && unclassifiedMachine(machine) {
		machine.Spec.NodeClass = host.class
		if *machine, err = typedobject.Update(ctx, r.store, machine); err != nil {
			return false, fmt.Errorf("classify unadmitted Machine %s: %w", name, err)
		}
	}
	return false, r.see(ctx, machine, host)
}

// machineOf reads the Machine of the name, or makes it; nil when the host is not to be kept, with full when that is
// because the site has as many unclassified Machines as it may.
func (r *discoveryReport) machineOf(
	ctx context.Context, name string, host discoveredHost,
) (machine *v1alpha1.Machine, full bool, err error) {
	known, err := typedobject.Get[v1alpha1.Machine](ctx, r.store, name)
	switch {
	case err == nil && r.updates(&known, host):
		return &known, false, nil
	case err == nil:
		return nil, false, nil
	case !apierrors.IsNotFound(err):
		return nil, false, fmt.Errorf("read Machine %s: %w", name, err)
	case host.class == "" && !r.keepsUnclassified(host):
		return nil, false, nil
	case host.class == "" && r.machines.unclassified >= maxUnclassified:
		return nil, true, nil
	}
	created, err := r.create(ctx, name, host.class)
	if err != nil {
		return nil, false, fmt.Errorf("keep Machine %s: %w", name, err)
	}
	return &created, false, nil
}

func (r *discoveryReport) keepsUnclassified(host discoveredHost) bool {
	return r.includeUnclassified && r.knowledge.mayBeCandidate(host)
}

// updates says whether what was seen of the host is written on the Machine that has its name.
func (r *discoveryReport) updates(machine *v1alpha1.Machine, host discoveredHost) bool {
	entry := machine.Status.Entry
	// A machine's entry key is continuity evidence after join, never a class match: such a key is not rediscovered
	// as a generic candidate.
	known := host.class != "" || entry.HostKeyFingerprint == host.HostKey || r.keepsUnclassified(host)
	discoveredHere := machine.Spec.Site == r.site && machine.Spec.Source == discoverySource
	// Hubs on one network all see its machines. A machine stays with the Hub that reported it first in this scan,
	// so it is not handed between them and looked at anew on every report.
	anotherHubs := entry.Via != r.via && entry.DiscoveryScanID == r.scanID
	return known && discoveredHere && !anotherHubs
}

// create makes the Machine of a host not seen before; one made meanwhile, by another Hub's report, is that Machine.
func (r *discoveryReport) create(ctx context.Context, name, class string) (v1alpha1.Machine, error) {
	machine, err := typedobject.Create(ctx, r.store, &v1alpha1.Machine{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Machine"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: identity.StationNamespace},
		Spec:       v1alpha1.MachineSpec{Site: r.site, Source: discoverySource, NodeClass: class},
	})
	if err == nil && class == "" {
		r.machines.unclassified++
	}
	if apierrors.IsAlreadyExists(err) {
		return typedobject.Get[v1alpha1.Machine](ctx, r.store, name)
	}
	return machine, err
}

// see writes what was seen of the host on its Machine's status.
func (r *discoveryReport) see(ctx context.Context, machine *v1alpha1.Machine, host discoveredHost) error {
	entry, previous := r.entryOf(machine, host), machine.Status.Entry
	moved := previous.Address != entry.Address || previous.Port != entry.Port || previous.Via != entry.Via
	rekeyed := previous.HostKeyFingerprint != entry.HostKeyFingerprint || previous.HostKeyAlgorithm != entry.HostKeyAlgorithm
	if moved || rekeyed {
		machine.Status.InspectedAt = nil // it is looked at anew
	}
	machine.Status.Entry = entry
	if _, err := typedobject.UpdateStatus(ctx, r.store, machine); err != nil {
		return fmt.Errorf("write what was seen of Machine %s: %w", machine.Name, err)
	}
	r.written[machine.Name] = true
	r.machines.addressOf[machine.Name] = host.Address
	if host.MAC == "" && host.class == "" {
		r.machines.byHostKey[entry.HostKeyFingerprint] = machine.Name
	}
	return nil
}

// entryOf is the entry device of the host's Machine as this report saw it.
func (r *discoveryReport) entryOf(machine *v1alpha1.Machine, host discoveredHost) v1alpha1.MachineEntry {
	hostKey := host.HostKey
	// A machine that shows its class's factory key is written with it: station-controller looks at it by that key,
	// and a machine set up anew is joined again.
	key := r.knowledge.entryKeyOf[joinedNode{machine.Status.ClusterID, machine.Status.NodeName}]
	if key != "" && host.class == "" {
		hostKey = key
	}
	lastSeen := metav1.NewTime(r.now)
	return v1alpha1.MachineEntry{
		Address: host.Address, Port: int32(host.Port), MAC: strings.ToLower(host.MAC),
		HostKeyFingerprint: hostKey, HostKeyAlgorithm: host.HostKeyAlgorithm, Banner: host.Banner,
		Via: r.via, LastSeen: &lastSeen, DiscoveryScanID: r.scanID,
	}
}
