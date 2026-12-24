package stationidentity

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	stationnetwork "github.com/rlinf/rlark/astribot/station/network"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// discoverySource is the source (Machine spec.source) of a Machine kept for a host a hub reported.
const discoverySource = "Discovery"

// discoveryIndex is what the hosts of one hub's report are matched against.
type discoveryIndex struct {
	site, via, scanID   string
	includeUnclassified bool
	unclassified        int
	// enrolled is the addresses of the site's enrolled members, classOf the NodeClass of each factory host key,
	// ownKey the entry key of each joined machine by its cluster and node, and knownKeys those keys.
	enrolled  map[string]bool
	classOf   map[string]string
	ownKey    map[[2]string]string
	knownKeys map[string]bool
	// A machine with a host key of its own (an unclassified SSH host or a joined robot whose entry key was rotated)
	// is known by its SSH host key fingerprint across subnets and lease changes. A routed machine showing a shared
	// class factory key is matched at its current address until station-controller reads its serial and x86 host key.
	byHostKey, byRoutedAddress, addressOfName map[string]string
	reported                                  map[string]bool
}

// discoveryIndex reads what the site of the scan's hub knows.
func (d *NetworkDocuments) discoveryIndex(ctx context.Context, scan *pendingScan) (*discoveryIndex, error) {
	hub := scan.hub.Status
	index := &discoveryIndex{
		site: hub.Site, via: net.JoinHostPort(hub.TunnelAddress, strconv.Itoa(stationnetwork.DiscoveryRelayPort)),
		scanID: scan.ID, includeUnclassified: scan.discovery.IncludeUnclassified,
		enrolled: map[string]bool{}, classOf: map[string]string{}, ownKey: map[[2]string]string{}, knownKeys: map[string]bool{},
		byHostKey: map[string]string{}, byRoutedAddress: map[string]string{}, addressOfName: map[string]string{}, reported: map[string]bool{},
	}
	enrollments, err := listed[v1alpha1.NetworkEnrollmentList](ctx, d.Client, NetworkEnrollmentGVR, "")
	if err != nil {
		return nil, fmt.Errorf("list enrolled members: %w", err)
	}
	index.indexEnrolled(enrollments.Items)
	classes, err := listed[v1alpha1.NodeClassList](ctx, d.Client, NodeClassGVR, "")
	if err != nil {
		return nil, fmt.Errorf("list NodeClasses: %w", err)
	}
	index.indexClasses(classes.Items)
	admissions, err := listed[v1alpha1.NodeAdmissionList](ctx, d.Client, NodeAdmissionGVR, "")
	if err != nil {
		return nil, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	index.indexAdmissions(admissions.Items)
	machines, err := listed[v1alpha1.MachineList](ctx, d.Client, MachineGVR, identity.StationNamespace)
	if err != nil {
		return nil, fmt.Errorf("list Machines: %w", err)
	}
	index.indexMachines(machines.Items)
	return index, nil
}

// listed lists a resource of a namespace ("", every one) as its API type.
func listed[T any](ctx context.Context, client dynamic.Interface, resource schema.GroupVersionResource, namespace string) (*T, error) {
	list, err := client.Resource(resource).Namespace(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return typed[T](list.UnstructuredContent()), nil
}

// indexEnrolled notes the addresses of the site's members: a discovery report is evidence, not a request to turn an
// existing member into a candidate.
func (x *discoveryIndex) indexEnrolled(enrollments []v1alpha1.NetworkEnrollment) {
	for _, enrollment := range enrollments {
		if enrollment.Status.Site != x.site || enrollment.Status.Phase != v1alpha1.NetworkEnrollmentEnrolled {
			continue
		}
		for _, address := range append(enrollment.Spec.Addresses, enrollment.Status.Address) {
			if address != "" {
				x.enrolled[address] = true
			}
		}
	}
}

func (x *discoveryIndex) indexClasses(classes []v1alpha1.NodeClass) {
	for _, class := range classes {
		if class.Spec.Discovery == nil {
			continue
		}
		for _, fingerprint := range class.Spec.Discovery.HostKeyFingerprints {
			x.classOf[fingerprint] = class.Name
		}
	}
}

// indexAdmissions notes the key each entry device was given when its machine joined: after that the machine is known
// by it, not by a key a report says it shows (station-controller looks at it).
func (x *discoveryIndex) indexAdmissions(admissions []v1alpha1.NodeAdmission) {
	for _, admission := range admissions {
		key := admission.Annotations[v1alpha1.EntryHostKeyAnnotation]
		x.ownKey[[2]string{admission.Spec.ClusterID, admission.Name}] = key
		if key != "" {
			x.knownKeys[key] = true
		}
	}
}

// indexMachines counts the site's unclassified Machines and indexes the discovered ones by host key, address and name.
func (x *discoveryIndex) indexMachines(machines []v1alpha1.Machine) {
	for i := range machines {
		machine := &machines[i]
		if machine.Spec.Site != x.site {
			continue
		}
		if unclassifiedMachine(machine) {
			x.unclassified++
		}
		if machine.Spec.Source != discoverySource {
			continue
		}
		entry, joined := machine.Status.Entry, machine.Status.NodeName != ""
		x.addressOfName[machine.Name] = entry.Address
		if entry.MAC != "" {
			continue
		}
		factoryKey := x.classOf[entry.HostKeyFingerprint] != ""
		if !factoryKey {
			indexMachine(x.byHostKey, entry.HostKeyFingerprint, machine.Name, joined)
		}
		indexMachine(x.byRoutedAddress, entry.Address, machine.Name, joined)
	}
}

// indexMachine names the machine of a key, if it has one: the first one found, or else a joined one.
func indexMachine(names map[string]string, key, name string, joined bool) {
	if key != "" && (names[key] == "" || joined) {
		names[key] = name
	}
}

// unclassifiedMachine says the Machine has no class and no admission and has not been looked at beyond its discovery.
func unclassifiedMachine(machine *v1alpha1.Machine) bool {
	phase := machine.Status.Phase
	return machine.Spec.NodeClass == "" && machine.Spec.Admit == nil && (phase == "" || phase == v1alpha1.MachineDiscovered)
}

// name is the Machine a valid host is kept as. On the hub's own network a machine is known by its hardware address;
// behind a router, by its SSH host key fingerprint (or by its address while its entry device shares a class's
// factory key).
func (x *discoveryIndex) name(host nodeapi.Host, ip net.IP, class string) string {
	switch {
	case host.MAC != "":
		return x.site + "-" + strings.ReplaceAll(strings.ToLower(host.MAC), ":", "")
	case x.byHostKey[host.HostKey] != "":
		return x.byHostKey[host.HostKey]
	case class == "":
		return hostKeyMachineName(x.site, host.HostKey)
	case x.byRoutedAddress[host.Address] != "":
		return x.byRoutedAddress[host.Address]
	}
	base := fmt.Sprintf("%s-ip%x", x.site, []byte(ip.To4()))
	name := base
	for suffix := 2; x.addressOfName[name] != "" && x.addressOfName[name] != host.Address; suffix++ {
		name = fmt.Sprintf("%s-%d", base, suffix)
	}
	return name
}

func hostKeyMachineName(site, fingerprint string) string {
	return site + "-hk" + hexDigest([]byte(fingerprint))[:12]
}
