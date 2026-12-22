package stationidentity

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

// discoveryRelayPort is DiscoveryRelayPort of astribot/station/network:
// where a hub relays connections to the hosts it found.
const discoveryRelayPort = 18022

// entryHostKeyAnnotation is EntryHostKeyAnnotation of
// astribot/station/controller: on a NodeAdmission, the host key its machine's
// entry device was given when it joined.
const entryHostKeyAnnotation = "rlark.io/entry-host-key"

var (
	hardwareAddressPattern = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)
	hostKeyPattern         = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
)

type discoveredRequest struct {
	documentRequest
	Hosts  []discoveredHost `json:"hosts"`
	ScanID string           `json:"scan_id,omitempty"`
	Final  bool             `json:"final,omitempty"`
	Failed bool             `json:"failed,omitempty"`
}

// discoveredHost is a host a hub saw show a host key it looks for: the
// factory's of a machine that has not joined, or the one a machine's entry
// device was given when it joined (astribot/station-gateway).
type discoveredHost struct {
	Address          string `json:"address"`
	Port             int    `json:"port"`
	MAC              string `json:"mac"`
	HostKey          string `json:"host_key"`
	HostKeyAlgorithm string `json:"host_key_algorithm,omitempty"`
	Banner           string `json:"ssh_banner,omitempty"`
	Unclassified     bool   `json:"unclassified,omitempty"`
}

// ServeDiscovered takes what a hub of a site that declares discovery found on
// the site's network, for the hub's own identity, and keeps a Machine for
// every host whose key a NodeClass declares as its factory's. A host that
// shows the key its Machine is known by is that machine, wherever its lease
// has put it. It writes what was seen and where; what the machine is,
// station-controller reads.
func (d *NetworkDocuments) ServeDiscovered(w http.ResponseWriter, r *http.Request) {
	var request discoveredRequest
	if !decodeBody(w, r, &request) || !d.proven(w, request.documentRequest) {
		return
	}
	if len(request.Hosts) > 256 {
		writeError(w, http.StatusBadRequest, "at most 256 hosts")
		return
	}
	if request.ScanID == "" || request.Failed && (!request.Final || len(request.Hosts) != 0) {
		writeError(w, http.StatusBadRequest, "invalid discovery scan result")
		return
	}
	scan, hub, err := d.pendingDiscoveryScan(r.Context(), request.PublicKey)
	if err != nil {
		log.Printf("discovery scan: %v", err)
		writeError(w, http.StatusServiceUnavailable, "discovery scan storage unavailable")
		return
	}
	if scan.ID != request.ScanID || hub == nil {
		writeError(w, http.StatusConflict, "the discovery scan is no longer pending for this Hub")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), scan.StartedAt.Add(DiscoveryScanLifetime).Sub(clock(d.Now)))
	defer cancel()
	status := http.StatusOK
	if !request.Failed {
		status, err = d.discovered(ctx, request.Hosts, hub, request.ScanID)
	}
	if err == nil && request.Final && (status == http.StatusOK || status == http.StatusTooManyRequests) {
		err = d.finishDiscoveryScan(ctx, hub, request.PublicKey, request.ScanID, request.Failed || status == http.StatusTooManyRequests)
	}
	if err != nil {
		log.Printf("discovered machines: %v", err)
		writeError(w, http.StatusServiceUnavailable, "machine storage unavailable")
		return
	}
	if status != http.StatusOK {
		message := "this node does not look for machines"
		if status == http.StatusTooManyRequests {
			message = "the site has reached its unclassified Machine limit"
		}
		writeError(w, status, message)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"hosts": len(request.Hosts)})
}

func (d *NetworkDocuments) discovered(ctx context.Context, hosts []discoveredHost, hub *unstructured.Unstructured, scanID string) (int, error) {
	index, err := d.discoveryIndex(ctx, hub, scanID)
	if err != nil {
		return 0, err
	}
	if index == nil {
		return http.StatusForbidden, nil
	}
	machines := d.Client.Resource(MachineGVR).Namespace("station-system")
	atCapacity, now := false, clock(d.Now)
	for _, host := range hosts {
		full, err := index.keep(ctx, machines, host, now)
		if err != nil {
			return 0, err
		}
		atCapacity = atCapacity || full
	}
	if atCapacity {
		return http.StatusTooManyRequests, nil
	}
	return http.StatusOK, nil
}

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

// discoveryIndex reads what the hub's site knows; nil when the hub is no Hub of a site that declares discovery.
func (d *NetworkDocuments) discoveryIndex(ctx context.Context, hub *unstructured.Unstructured, scanID string) (*discoveryIndex, error) {
	status := typed[v1alpha1.NetworkEnrollment](hub.Object).Status
	site, tunnel := status.Site, status.TunnelAddress
	network, err := ReadSiteNetwork(ctx, d.Client)
	if err != nil {
		return nil, fmt.Errorf("read the SiteNetwork: %w", err)
	}
	discovery := siteDiscovery(typed[v1alpha1.SiteNetwork](network.Object), site)
	if !discovery.Enabled || status.Role != "Hub" || tunnel == "" {
		return nil, nil
	}
	via := net.JoinHostPort(tunnel, strconv.Itoa(discoveryRelayPort))
	index := &discoveryIndex{site: site, via: via, scanID: scanID, includeUnclassified: discovery.IncludeUnclassified,
		enrolled: map[string]bool{}, classOf: map[string]string{}, ownKey: map[[2]string]string{}, knownKeys: map[string]bool{},
		byHostKey: map[string]string{}, byRoutedAddress: map[string]string{}, addressOfName: map[string]string{}, reported: map[string]bool{}}
	// A discovery report is evidence, not a request to turn an existing member into a candidate.
	enrollments, err := d.Client.Resource(NetworkEnrollmentGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list enrolled members: %w", err)
	}
	for _, enrollment := range typed[v1alpha1.NetworkEnrollmentList](enrollments.UnstructuredContent()).Items {
		if enrollment.Status.Site != site || enrollment.Status.Phase != v1alpha1.NetworkEnrollmentEnrolled {
			continue
		}
		for _, address := range append(enrollment.Spec.Addresses, enrollment.Status.Address) {
			if address != "" {
				index.enrolled[address] = true
			}
		}
	}
	classes, err := d.Client.Resource(NodeClassGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list NodeClasses: %w", err)
	}
	for _, class := range typed[v1alpha1.NodeClassList](classes.UnstructuredContent()).Items {
		if class.Spec.Discovery == nil {
			continue
		}
		for _, fingerprint := range class.Spec.Discovery.HostKeyFingerprints {
			index.classOf[fingerprint] = class.Name
		}
	}
	// The key an entry device was given when its machine joined: after that the machine is known by it, not by a
	// key a report says it shows (station-controller looks at it).
	admissions, err := d.Client.Resource(NodeAdmissionGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	for _, admission := range typed[v1alpha1.NodeAdmissionList](admissions.UnstructuredContent()).Items {
		key := admission.Annotations[entryHostKeyAnnotation]
		index.ownKey[[2]string{admission.Spec.ClusterID, admission.Name}] = key
		if key != "" {
			index.knownKeys[key] = true
		}
	}
	machines, err := d.Client.Resource(MachineGVR).Namespace("station-system").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list Machines: %w", err)
	}
	index.indexMachines(typed[v1alpha1.MachineList](machines.UnstructuredContent()).Items)
	return index, nil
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
		if machine.Spec.Source != "Discovery" {
			continue
		}
		entry, joined := machine.Status.Entry, machine.Status.NodeName != ""
		x.addressOfName[machine.Name] = entry.Address
		if entry.MAC != "" {
			continue
		}
		fingerprint := entry.HostKeyFingerprint
		if fingerprint != "" && x.classOf[fingerprint] == "" && (x.byHostKey[fingerprint] == "" || joined) {
			x.byHostKey[fingerprint] = machine.Name
		}
		if entry.Address != "" && (x.byRoutedAddress[entry.Address] == "" || joined) {
			x.byRoutedAddress[entry.Address] = machine.Name
		}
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
func (x *discoveryIndex) name(host discoveredHost, ip net.IP, class string) string {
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

// keep writes what was seen of one host on its Machine, creating it if need be; full says the host was left out
// because the site has as many unclassified Machines as it may.
func (x *discoveryIndex) keep(ctx context.Context, machines dynamic.ResourceInterface, host discoveredHost, now time.Time) (full bool, err error) {
	if !validHost(host) {
		return false, nil
	}
	class, ip := x.classOf[host.HostKey], net.ParseIP(host.Address)
	name := x.name(host, ip, class)
	if x.reported[name] {
		return false, nil
	}
	object, err := machines.Get(ctx, name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("read Machine %s: %w", name, err)
	}
	found, machine := err == nil, &v1alpha1.Machine{}
	if found {
		machine = typed[v1alpha1.Machine](object.Object)
	}
	// A machine's entry key is continuity evidence after join, never a class match: such a key is not rediscovered
	// as a generic candidate.
	entry := machine.Status.Entry
	sameMachine := found && entry.HostKeyFingerprint == host.HostKey
	if class == "" && !sameMachine && !x.keepsUnclassified(host, ip) {
		return false, nil
	}
	if found && (machine.Spec.Site != x.site || machine.Spec.Source != "Discovery") {
		return false, nil
	}
	if class == "" && !sameMachine && !found && x.unclassified >= 512 {
		return true, nil
	}
	// Hubs on one network all see its machines. A machine stays with the Hub that reported it first in this scan,
	// so it is not handed between them and looked at anew on every report.
	if found && entry.Via != x.via && entry.DiscoveryScanID == x.scanID {
		return false, nil
	}
	if !found {
		object, err = machines.Create(ctx, untyped(&v1alpha1.Machine{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Machine"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "station-system"},
			Spec:       v1alpha1.MachineSpec{Site: x.site, Source: "Discovery", NodeClass: class},
		}), metav1.CreateOptions{})
		if err == nil && class == "" {
			x.unclassified++
		}
		if apierrors.IsAlreadyExists(err) {
			object, err = machines.Get(ctx, name, metav1.GetOptions{})
		}
		if err != nil {
			return false, fmt.Errorf("keep Machine %s: %w", name, err)
		}
		machine = typed[v1alpha1.Machine](object.Object)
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

// see writes what was seen of the host on its Machine's status.
func (x *discoveryIndex) see(ctx context.Context, machines dynamic.ResourceInterface, machine *v1alpha1.Machine, host discoveredHost, class string, now time.Time) error {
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
	// A machine that shows up changed is looked at anew.
	if previous := machine.Status.Entry; previous.Address != entry.Address || previous.Port != entry.Port ||
		previous.HostKeyFingerprint != hostKey || previous.HostKeyAlgorithm != entry.HostKeyAlgorithm || previous.Via != x.via {
		machine.Status.InspectedAt = nil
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

// validHost says one reported host is well formed: an IPv4 address, an SSH host key fingerprint and, on the hub's
// own network, a unicast hardware address.
func validHost(host discoveredHost) bool {
	ip := net.ParseIP(host.Address)
	if ip == nil || ip.To4() == nil || !hostKeyPattern.MatchString(host.HostKey) || host.Port < 1 || host.Port > 65535 ||
		len(host.Banner) > 200 || len(host.HostKeyAlgorithm) > 64 {
		return false
	}
	if host.MAC == "" {
		return true
	}
	mac, err := net.ParseMAC(host.MAC)
	return err == nil && len(mac) == 6 && mac[0]&1 == 0 && hardwareAddressPattern.MatchString(strings.ToLower(host.MAC))
}

// keepsUnclassified says a host no class claims may become a Machine: the site asks for such hosts, the hub saw a
// plain SSH server, and it is on a private network and neither a member nor a joined machine.
func (x *discoveryIndex) keepsUnclassified(host discoveredHost, ip net.IP) bool {
	privateNetwork := ip.IsPrivate() || ip.IsLinkLocalUnicast()
	return x.includeUnclassified && host.Unclassified && !x.knownKeys[host.HostKey] && !x.enrolled[host.Address] &&
		privateNetwork && validDiscoverySSH(host)
}

func hostKeyMachineName(site, fingerprint string) string {
	sum := sha256.Sum256([]byte(fingerprint))
	return fmt.Sprintf("%s-hk%x", site, sum[:6])
}

func validDiscoverySSH(host discoveredHost) bool {
	switch host.HostKeyAlgorithm {
	case "ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa":
		return strings.HasPrefix(host.Banner, "SSH-") && !strings.ContainsAny(host.Banner, "\r\n")
	default:
		return false
	}
}

// ReadSiteNetwork reads the SiteNetwork; an empty one when none is declared.
func ReadSiteNetwork(ctx context.Context, station dynamic.Interface) (*unstructured.Unstructured, error) {
	network, err := station.Resource(SiteNetworkGVR).Namespace("station-system").Get(ctx, "default", metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return &unstructured.Unstructured{Object: map[string]interface{}{}}, nil
	}
	return network, err
}

// siteDiscovery is the discovery the SiteNetwork declares for the site; a disabled one when it declares none.
func siteDiscovery(network *v1alpha1.SiteNetwork, site string) v1alpha1.SiteNetworkDiscovery {
	for _, entry := range network.Spec.Sites {
		if entry.Name == site && entry.Discovery != nil {
			return *entry.Discovery
		}
	}
	return v1alpha1.SiteNetworkDiscovery{}
}
