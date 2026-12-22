package controller

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// NetworkReconciler answers every NetworkEnrollment from the one SiteNetwork:
// it allocates addresses, computes each node's peers and routes, and writes
// the result to the enrollment's status, where station-api serves it.
// The whole network is one reconcile key, so answers never race.
//
// It also says what the Hubs see of every Leaf (status.links). Hubs report
// every 30 s; rather than compute the network on each report, the reconcile
// repeats every linkInterval and reads the reports the enrollments hold
// (status.observation). A Leaf's status is written when a link changes state
// and, while a link is Unanswered, once per Hub report to keep the counter
// the next report is compared with; a Connected or Silent link writes nothing.
type NetworkReconciler struct {
	client  client.Client
	reader  client.Reader
	network types.NamespacedName
	now     func() time.Time
	// MemberCredentialNamespaces hold the Secrets the management plane
	// reaches the member clusters' APIs with.
	MemberCredentialNamespaces []string
}

const (
	linkInterval = 30 * time.Second
	// A session that is alive has a handshake at most two minutes old; a
	// Leaf whose handshakes fail gives up the old session after three.
	linkHandshakeAge = 3 * time.Minute
	// A Hub that has not reported for this long says nothing about its Leaves.
	linkReportAge = 2 * time.Minute
)

func NewNetworkReconciler(writer client.Client, reader client.Reader, siteNetwork types.NamespacedName, now func() time.Time) *NetworkReconciler {
	return &NetworkReconciler{client: writer, reader: reader, network: siteNetwork, now: now}
}

func (r *NetworkReconciler) SetupWithManager(mgr manager.Manager) error {
	whole := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: r.network}}
	})
	return ctrl.NewControllerManagedBy(mgr).Named("site-network").
		For(&stationv1alpha1.SiteNetwork{}).
		Watches(&stationv1alpha1.NetworkEnrollment{}, whole, builder.WithPredicates(predicate.Funcs{
			// Heartbeats touch every enrollment's status; only its spec, or
			// its node going into or out of Conflict, alters the network.
			UpdateFunc: func(e event.UpdateEvent) bool {
				before, after := e.ObjectOld.(*stationv1alpha1.NetworkEnrollment), e.ObjectNew.(*stationv1alpha1.NetworkEnrollment)
				return before.Generation != after.Generation || (nodeState(before) == stationv1alpha1.NodeStateConflict) != (nodeState(after) == stationv1alpha1.NodeStateConflict)
			},
		})).
		Watches(&stationv1alpha1.NodeAdmission{}, whole).
		Watches(&stationv1alpha1.NodeClass{}, whole).
		Watches(&stationv1alpha1.Machine{}, whole, builder.WithPredicates(predicate.Funcs{
			// Every sighting touches a Machine's status; only the key its
			// entry device shows alters what the hubs look for.
			UpdateFunc: func(e event.UpdateEvent) bool {
				before, after := e.ObjectOld.(*stationv1alpha1.Machine), e.ObjectNew.(*stationv1alpha1.Machine)
				return before.Status.Entry.HostKeyFingerprint != after.Status.Entry.HostKeyFingerprint
			},
		})).
		Complete(r)
}

const (
	relayTokenNamespace = "default"
	relayTokenPrefix    = "station-relay-token-"
)

func relayTokenName(site string) string { return relayTokenPrefix + site }

func validRelayToken(value []byte) bool {
	decoded, err := base64.StdEncoding.DecodeString(string(value))
	return err == nil && len(decoded) == 32 && base64.StdEncoding.EncodeToString(decoded) == string(value)
}

// gatewayRelayCondition reads one high-entropy token per discovery-enabled site.
// The token is never put in status or error text, and only a document level
// that explicitly supports it receives the value.
func (r *NetworkReconciler) gatewayRelayCondition(ctx context.Context, spec stationv1alpha1.SiteNetworkSpec) (metav1.Condition, bool) {
	enabled := false
	var missing, invalid, unreadable []string
	for _, site := range spec.Sites {
		if site.Discovery == nil || !site.Discovery.Enabled {
			continue
		}
		enabled = true
		secret := &corev1.Secret{}
		name := relayTokenName(site.Name)
		if err := r.reader.Get(ctx, types.NamespacedName{Namespace: relayTokenNamespace, Name: name}, secret); apierrors.IsNotFound(err) {
			missing = append(missing, name)
		} else if err != nil {
			unreadable = append(unreadable, name)
		} else if !validRelayToken(secret.Data["token"]) {
			invalid = append(invalid, name)
		}
	}
	if !enabled {
		return metav1.Condition{}, false
	}
	condition := metav1.Condition{Type: "GatewayRelayReady", Status: metav1.ConditionTrue, Reason: "TokensAvailable", Message: "Gateway relay tokens are configured for discovery-enabled sites"}
	switch {
	case len(unreadable) > 0:
		condition.Status, condition.Reason = metav1.ConditionFalse, "SecretUnreadable"
		condition.Message = "Gateway relay is unavailable; grant read access to Secret(s): " + strings.Join(unreadable, ", ")
	case len(missing) > 0:
		condition.Status, condition.Reason = metav1.ConditionFalse, "SecretMissing"
		condition.Message = "Gateway relay is unavailable; create Secret(s): " + strings.Join(missing, ", ")
	case len(invalid) > 0:
		condition.Status, condition.Reason = metav1.ConditionFalse, "TokenInvalid"
		condition.Message = "Gateway relay is unavailable; Secret token must be base64 for 32 random bytes: " + strings.Join(invalid, ", ")
	}
	return condition, true
}

// Reconcile answers every enrollment. station-api writes admissions while this
// runs; losing such a race is not an error, the network is computed again.
func (r *NetworkReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	if req.NamespacedName != r.network {
		return reconcile.Result{}, nil
	}
	result, err := r.reconcile(ctx)
	if apierrors.IsConflict(err) {
		return reconcile.Result{Requeue: true}, nil
	}
	return result, err
}

// networkPass is what one reconcile knows of the network while it builds the
// members and answers them. Each part is written by one step, in this order:
// topology, allocateAddresses, the members (enrollmentMembers, declaredMembers,
// admissionMembers), then answer; a step reads only the parts before it.
type networkPass struct {
	spec stationv1alpha1.SiteNetworkSpec
	networkSites
	networkNodes
	networkMembers
	networkAnswers
}

// networkSites is what topology reads of the SiteNetwork's sites.
type networkSites struct {
	siteOfCluster map[string]string
	siteDeclared  map[string]bool
}

// networkNodes is what allocateAddresses makes of the declared nodes and the admissions.
type networkNodes struct {
	// declared is the SiteNetwork's node of an ID, or the leaf an admission
	// the SiteNetwork does not declare makes of it.
	declared   map[string]stationv1alpha1.SiteNetworkNode
	admissions map[string]*stationv1alpha1.NodeAdmission
	// holderOf is the node an address is by its admission. A node the SiteNetwork
	// declares at such an address is left out, never let take it from the node that has it.
	holderOf map[string]string
	// noAddress is why an admission has no tunnel address, or its code none.
	noAddress map[string]error
}

// networkMembers are the members, and how each one takes part.
type networkMembers struct {
	members []network.Member
	// enrollmentMembers: every enrollment's answer, and those that are members.
	answers      map[string]*stationv1alpha1.NetworkEnrollmentStatus
	enrollmentOf map[string]*stationv1alpha1.NetworkEnrollment
	enrolled     map[string]bool
	// declaredMembers and admissionMembers: members with no enrollment to answer.
	declaredOnly, keyDeclared map[string]bool
	addressTaken              []string
	joining                   map[string]*stationv1alpha1.NodeAdmission
}

// networkAnswers are the documents answer gives the members an admission declares.
type networkAnswers struct {
	admitted    map[string]stationv1alpha1.NodeAdmissionStatus
	joinConfigs map[string]string
}

// siteOf is the site a node names (the SiteNetwork's entry before its
// admission), or else its cluster's.
func (p *networkPass) siteOf(clusterID, nodeName string) string {
	id := clusterID + "/" + nodeName
	if site := p.declared[id].Site; site != "" {
		return site
	}
	if admission := p.admissions[id]; admission != nil && admission.Spec.Site != "" {
		return admission.Spec.Site
	}
	return p.siteOfCluster[clusterID]
}

func (r *NetworkReconciler) reconcile(ctx context.Context) (reconcile.Result, error) {
	var siteNetwork stationv1alpha1.SiteNetwork
	if err := r.reader.Get(ctx, r.network, &siteNetwork); apierrors.IsNotFound(err) {
		return reconcile.Result{}, nil
	} else if err != nil {
		return reconcile.Result{}, fmt.Errorf("read SiteNetwork: %w", err)
	}
	var enrollments stationv1alpha1.NetworkEnrollmentList
	if err := r.reader.List(ctx, &enrollments); err != nil {
		return reconcile.Result{}, fmt.Errorf("list NetworkEnrollments: %w", err)
	}
	var admissionList stationv1alpha1.NodeAdmissionList
	if err := r.reader.List(ctx, &admissionList); err != nil {
		return reconcile.Result{}, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	slices.SortFunc(admissionList.Items, func(a, b stationv1alpha1.NodeAdmission) int {
		return strings.Compare(a.Spec.ClusterID+"/"+a.Name, b.Spec.ClusterID+"/"+b.Name)
	})
	slices.SortFunc(enrollments.Items, func(a, b stationv1alpha1.NetworkEnrollment) int {
		return strings.Compare(a.Spec.ClusterID+"/"+a.Name, b.Spec.ClusterID+"/"+b.Name)
	})
	spec := siteNetwork.Spec
	// The network does not wait for a credential that cannot be kept; it is tried again with the next pass.
	if err := r.keepMemberCredentials(ctx, spec); err != nil {
		log.FromContext(ctx).Error(err, "keep the member credentials")
	}
	topology, sites, err := r.topology(ctx, spec)
	if err != nil {
		return reconcile.Result{}, err
	}
	nodes, err := r.allocateAddresses(ctx, spec, admissionList.Items)
	if err != nil {
		return reconcile.Result{}, err
	}
	pass := &networkPass{spec: spec, networkSites: sites, networkNodes: nodes}
	pass.enrollmentMembers(enrollments.Items)
	pass.declaredMembers()
	r.admissionMembers(pass)
	slices.SortFunc(pass.members, func(a, b network.Member) int { return strings.Compare(a.ID, b.ID) })
	now := r.now()
	status, conditions := pass.compute(topology, siteNetwork.Status, now)
	if err := r.answerEnrollments(ctx, pass, enrollments.Items); err != nil {
		return reconcile.Result{}, err
	}
	if err := r.answerAdmissions(ctx, pass); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{RequeueAfter: linkInterval}, r.writeStatus(ctx, &siteNetwork, status, conditions, now)
}

// compute computes the network and gives every member its answer; it returns
// the SiteNetwork's status and its Ready and FullyConnected conditions.
func (p *networkPass) compute(topology network.Topology, previous stationv1alpha1.SiteNetworkStatus, now time.Time) (stationv1alpha1.SiteNetworkStatus, []metav1.Condition) {
	status := *previous.DeepCopy()
	status.Members, status.Unreachable, status.Declared = 0, nil, nil
	ready := metav1.Condition{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Computed", Message: "every enrollment is answered from the current topology"}
	if len(p.addressTaken) > 0 {
		ready = metav1.Condition{Type: "Ready", Status: metav1.ConditionFalse, Reason: "AddressTaken", Message: strings.Join(p.addressTaken, "; ") + ": left out"}
	}
	connected := metav1.Condition{Type: "FullyConnected", Status: metav1.ConditionTrue, Reason: "AllPairsReachable", Message: "every pair of members has a path"}
	result, err := network.Compute(topology, p.members)
	// A code's tunnel is to reach Station API, not every member.
	result.Unreachable = slices.DeleteFunc(result.Unreachable, func(pair string) bool {
		from, to, _ := strings.Cut(pair, " -> ")
		return p.joining[from] != nil || p.joining[to] != nil
	})
	if err != nil {
		ready = metav1.Condition{Type: "Ready", Status: metav1.ConditionFalse, Reason: "InvalidTopology", Message: err.Error()}
		for _, member := range p.members {
			if p.declaredOnly[member.ID] {
				continue
			}
			answer, last := p.answers[member.ID], p.enrollmentOf[member.ID].Status
			answer.Phase, answer.Reason = stationv1alpha1.NetworkEnrollmentPending, "the SiteNetwork is invalid: "+err.Error()
			// An enrolled node keeps the document it has until the declaration is valid again: it may have to fetch it.
			if last.Phase == stationv1alpha1.NetworkEnrollmentEnrolled {
				answer.Phase, answer.PublicKey, answer.Config, answer.ConfigHash = last.Phase, last.PublicKey, last.Config, last.ConfigHash
				answer.Address, answer.TunnelAddress = last.Address, last.TunnelAddress
			}
		}
	}
	memberOfKey := map[string]string{}
	for _, member := range p.members {
		memberOfKey[member.PublicKey] = member.ID
	}
	p.networkAnswers = networkAnswers{admitted: map[string]stationv1alpha1.NodeAdmissionStatus{}, joinConfigs: map[string]string{}}
	for _, member := range p.members {
		p.answer(member, result, err == nil, &status, memberOfKey, now)
	}
	if len(result.Unreachable) > 0 {
		status.Unreachable = result.Unreachable[:min(32, len(result.Unreachable))]
		connected = metav1.Condition{Type: "FullyConnected", Status: metav1.ConditionFalse, Reason: "UnreachablePairs", Message: strconv.Itoa(len(result.Unreachable)) + " ordered pairs of members have no path"}
	}
	return status, []metav1.Condition{ready, connected}
}

// writeStatus writes the SiteNetwork's status with its conditions, and the
// Gateway relay's where a site has discovery, if it changed.
func (r *NetworkReconciler) writeStatus(ctx context.Context, siteNetwork *stationv1alpha1.SiteNetwork, status stationv1alpha1.SiteNetworkStatus, conditions []metav1.Condition, now time.Time) error {
	if relay, enabled := r.gatewayRelayCondition(ctx, siteNetwork.Spec); enabled {
		conditions = append(conditions, relay)
	} else {
		apimeta.RemoveStatusCondition(&status.Conditions, "GatewayRelayReady")
	}
	status.ObservedGeneration = siteNetwork.Generation
	for _, condition := range conditions {
		condition.ObservedGeneration = siteNetwork.Generation
		condition.LastTransitionTime = metav1.NewTime(now)
		apimeta.SetStatusCondition(&status.Conditions, condition)
	}
	if reflect.DeepEqual(status, siteNetwork.Status) {
		return nil
	}
	siteNetwork.Status = status
	if err := r.client.Status().Update(ctx, siteNetwork); err != nil {
		return fmt.Errorf("update SiteNetwork status: %w", err)
	}
	return nil
}

// topology is the SiteNetwork's sites as network.Compute takes them, with
// what the hubs of a site with discovery look for: the factory host keys of
// every NodeClass, at the SSH ports of their entry devices, and at each site
// the keys its own machines' entry devices are known by. A machine that joined
// was given a key of its own; looked for by it, it is seen at whatever address
// its lease gives it next.
func (r *NetworkReconciler) topology(ctx context.Context, spec stationv1alpha1.SiteNetworkSpec) (network.Topology, networkSites, error) {
	var classes stationv1alpha1.NodeClassList
	if err := r.reader.List(ctx, &classes); err != nil {
		return network.Topology{}, networkSites{}, fmt.Errorf("list NodeClasses: %w", err)
	}
	looked := network.Discovery{RelayPort: network.DiscoveryRelayPort}
	for _, class := range classes.Items {
		if class.Spec.Discovery == nil || class.Spec.Access == nil {
			continue
		}
		looked.HostKeys = append(looked.HostKeys, class.Spec.Discovery.HostKeyFingerprints...)
		if port := int(class.Spec.Access.Entry.Port); !slices.Contains(looked.Ports, port) {
			looked.Ports = append(looked.Ports, port)
		}
	}
	slices.Sort(looked.Ports)
	var machines stationv1alpha1.MachineList
	if err := r.reader.List(ctx, &machines, client.InNamespace(r.network.Namespace)); err != nil {
		return network.Topology{}, networkSites{}, fmt.Errorf("list Machines: %w", err)
	}
	machineKeys := map[string][]string{}
	for _, machine := range machines.Items {
		if key := machine.Status.Entry.HostKeyFingerprint; key != "" && machineClassName(&machine) != "" {
			machineKeys[machine.Spec.Site] = append(machineKeys[machine.Spec.Site], key)
		}
	}
	sites := networkSites{siteOfCluster: map[string]string{}, siteDeclared: map[string]bool{}}
	topology := network.Topology{Pool: spec.Pool, MTU: int(spec.MTU), Interface: spec.Interface, ListenPort: int(spec.ListenPort), KeepaliveSeconds: int(spec.KeepaliveSeconds), Names: hostNames(spec.Names)}
	for _, site := range spec.Sites {
		computed := network.Site{Name: site.Name, Mesh: site.Mesh, Reaches: site.Reaches, Relay: site.Relay, Names: hostNames(site.Names), DNS: site.DNS, LeavesLocalOnly: site.LeavesLocalOnly}
		if site.LeafUplink != nil {
			computed.LeafUplink = &network.Uplink{Gateway: site.LeafUplink.Gateway}
		}
		if site.Discovery != nil && site.Discovery.Enabled && (len(looked.HostKeys) > 0 || site.Discovery.IncludeUnclassified) {
			discovery := looked
			discovery.HostKeys = append(slices.Clone(looked.HostKeys), machineKeys[site.Name]...)
			slices.Sort(discovery.HostKeys)
			discovery.HostKeys = slices.Compact(discovery.HostKeys)
			discovery.Ranges, discovery.IntervalSeconds = site.Discovery.Ranges, int(site.Discovery.IntervalSeconds)
			discovery.IncludeUnclassified = site.Discovery.IncludeUnclassified
			discovery.SSHPorts = make([]int, len(site.Discovery.SSHPorts))
			for i, port := range site.Discovery.SSHPorts {
				discovery.SSHPorts[i] = int(port)
			}
			computed.DiscoveryFrom = site.Discovery.From.ClusterID + "/" + site.Discovery.From.NodeName
			computed.Discovery = &discovery
		}
		topology.Sites = append(topology.Sites, computed)
		sites.siteDeclared[site.Name] = true
		for _, cluster := range site.Clusters {
			sites.siteOfCluster[cluster] = site.Name
		}
	}
	return topology, sites, nil
}

// enrollmentMembers answers every enrollment that cannot take part with why,
// and makes a member of every other one.
func (p *networkPass) enrollmentMembers(enrollments []stationv1alpha1.NetworkEnrollment) {
	movedTo := map[string]string{}
	for id, admission := range p.admissions {
		if admission.Spec.PublicKey != "" && admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined {
			movedTo[admission.Spec.PublicKey] = id
		}
	}
	p.networkMembers = networkMembers{answers: make(map[string]*stationv1alpha1.NetworkEnrollmentStatus, len(enrollments)), enrollmentOf: map[string]*stationv1alpha1.NetworkEnrollment{},
		enrolled: map[string]bool{}, declaredOnly: map[string]bool{}, keyDeclared: map[string]bool{}, joining: map[string]*stationv1alpha1.NodeAdmission{}}
	for i := range enrollments {
		enrollment := &enrollments[i]
		id := enrollment.Spec.ClusterID + "/" + enrollment.Name
		answer := &stationv1alpha1.NetworkEnrollmentStatus{ObservedGeneration: enrollment.Generation, Phase: stationv1alpha1.NetworkEnrollmentRejected, PublicKey: enrollment.Spec.PublicKey}
		p.answers[id], p.enrollmentOf[id] = answer, enrollment
		if p.leftOut(answer, enrollment, id, movedTo[enrollment.Spec.PublicKey]) {
			continue
		}
		node := p.declared[id]
		// A key the SiteNetwork declares is the operator's and wins over the
		// reported one: declaring a new key rekeys an enrolled node, whose
		// hubs would otherwise only ever know the key it enrolled with.
		answer.PublicKey = cmp.Or(node.PublicKey, answer.PublicKey)
		answer.Role = cmp.Or(node.Role, string(network.RoleLeaf))
		// A node the SiteNetwork declares without an address has its admission's.
		address := node.Address
		if admission := p.admissions[id]; address == "" && admission != nil {
			address = admission.Status.Address
		}
		if address == "" {
			answer.Reason = "the node has no tunnel address: it needs a node admission, or an address declared in SiteNetwork.spec.nodes"
			continue
		}
		member := nodeMember(id, answer.Site, network.Role(answer.Role), answer.PublicKey, address, node)
		for i := range member.Endpoints {
			if member.Endpoints[i].Address == "" && len(enrollment.Spec.Addresses) > 0 {
				port := cmp.Or(int(node.ListenPort), int(p.spec.ListenPort))
				member.Endpoints[i].Address = net.JoinHostPort(enrollment.Spec.Addresses[0], strconv.Itoa(port))
			}
		}
		if node.Uplink != nil {
			member.Uplink = &network.Uplink{Gateway: node.Uplink.Gateway}
		}
		p.members = append(p.members, member)
		p.enrolled[id] = true
	}
}

// leftOut says on an enrollment's answer why it cannot take part, if it cannot,
// and otherwise the site it is a member of.
func (p *networkPass) leftOut(answer *stationv1alpha1.NetworkEnrollmentStatus, enrollment *stationv1alpha1.NetworkEnrollment, id, movedTo string) bool {
	admission := p.admissions[id]
	switch {
	case enrollment.Spec.Retired:
		answer.Reason = "the node was removed; a machine admitted under the name takes the record over"
		return true
	case nodeState(enrollment) == stationv1alpha1.NodeStateConflict:
		answer.Reason = "the Node of this name has another UID than the record and no admission let it in: delete the record and it registers again"
		return true
	case enrollment.Spec.PublicKey == "":
		// A node with no key is recorded and is no member of the tunnel.
		answer.Phase, answer.Reason = stationv1alpha1.NetworkEnrollmentPending, "the node has not reported a public key"
		return true
	}
	answer.Site = p.siteOf(enrollment.Spec.ClusterID, enrollment.Name)
	switch {
	case answer.Site == "":
		answer.Reason = "cluster " + enrollment.Spec.ClusterID + " is not in any site of the SiteNetwork"
	case !p.siteDeclared[answer.Site]:
		answer.Reason = "the node names the site " + answer.Site + ", which the SiteNetwork does not have"
		answer.Site = ""
	case movedTo != "" && movedTo != id:
		// A machine that redeemed an admission elsewhere has moved: the
		// enrollment it left behind, under the same key, no longer speaks for it.
		answer.Reason = "the machine moved to " + movedTo
	case admission != nil && admission.Status.Phase != stationv1alpha1.NodeAdmissionJoined &&
		admission.Spec.PublicKey != "" && admission.Spec.PublicKey != enrollment.Spec.PublicKey:
		// A redeemed admission names the machine that now holds this node
		// name; an enrollment with another key is the machine it replaced.
		answer.Reason = "superseded by the machine admitted under this node name"
	default:
		return false
	}
	return true
}

// nodeMember is the member a node of the SiteNetwork is, with its endpoints and advertisements as declared.
func nodeMember(id, site string, role network.Role, publicKey, address string, node stationv1alpha1.SiteNetworkNode) network.Member {
	member := network.Member{
		ID: id, Site: site, Role: role, Relay: node.Relay, PublicKey: publicKey,
		Address: address, NodeAddress: node.NodeAddress, Interface: node.Interface, ListenPort: int(node.ListenPort),
	}
	for _, endpoint := range node.Endpoints {
		member.Endpoints = append(member.Endpoints, network.Endpoint{Address: endpoint.Address, Scope: network.EndpointScope(endpoint.Scope)})
	}
	for _, advertisement := range node.Advertise {
		member.Advertise = append(member.Advertise, network.Advertisement{CIDR: advertisement.CIDR, Sites: advertisement.Sites, Forward: advertisement.Forward})
	}
	return member
}

// declaredMembers: a declared node with a key takes part before it can enroll:
// its peers must know it for its tunnel, and with it its path to Station API,
// to exist. Its own document is published in the SiteNetwork's status (Declared).
func (p *networkPass) declaredMembers() {
	for _, node := range p.spec.Nodes {
		id := node.ClusterID + "/" + node.NodeName
		if node.PublicKey == "" || node.Address == "" || p.enrolled[id] {
			continue
		}
		if holder := p.holderOf[node.Address]; holder != "" && holder != id {
			p.addressTaken = append(p.addressTaken, fmt.Sprintf("%s is declared at %s, which is %s's", id, node.Address, holder))
			continue
		}
		p.declaredOnly[id], p.keyDeclared[id] = true, true
		p.members = append(p.members, nodeMember(id, p.siteOf(node.ClusterID, node.NodeName), network.Role(node.Role), node.PublicKey, node.Address, node))
	}
}

// answer gives a member its computed document: in its enrollment's answer,
// or, declared ahead of its enrollment, in the SiteNetwork's or its
// admission's status. A leaf's answer also says what its hubs see of it.
func (p *networkPass) answer(member network.Member, result network.Result, valid bool, status *stationv1alpha1.SiteNetworkStatus, memberOfKey map[string]string, now time.Time) {
	config, ok := result.Configs[member.ID]
	if p.declaredOnly[member.ID] {
		// It is in its peers' configurations and has no enrollment to answer.
		if !ok {
			return
		}
		data, hash := document(config)
		if p.joining[member.ID] != nil {
			p.joinConfigs[member.ID] = data
			return
		}
		status.Members++
		if p.keyDeclared[member.ID] {
			clusterID, nodeName, _ := strings.Cut(member.ID, "/")
			status.Declared = append(status.Declared, stationv1alpha1.SiteNetworkDeclaredConfig{ClusterID: clusterID, NodeName: nodeName, Config: data, ConfigHash: hash})
		}
		if p.admissions[member.ID] != nil {
			p.admitted[member.ID] = stationv1alpha1.NodeAdmissionStatus{Config: data, ConfigHash: hash, PublicKey: member.PublicKey}
		}
		return
	}
	answer := p.answers[member.ID]
	answer.Problems = result.Problems[member.ID]
	answer.Relay = result.Relays[member.ID]
	if !ok {
		if valid {
			answer.Reason = "the node is not configurable: " + fmt.Sprint(answer.Problems)
		}
		return
	}
	answer.Phase, answer.Reason = stationv1alpha1.NetworkEnrollmentEnrolled, ""
	// Until the node reports the declared key it is off the tunnel: either
	// it is being rekeyed or the declaration is stale; say so either way.
	if answer.PublicKey != p.enrollmentOf[member.ID].Spec.PublicKey {
		answer.Reason = "the SiteNetwork declares another key: the node is rekeyed and must start with it"
	}
	answer.Config, answer.ConfigHash = document(config)
	answer.TunnelAddress, answer.Address = member.Address, cmp.Or(member.NodeAddress, member.Address)
	status.Members++
	if member.Role == network.RoleLeaf {
		answer.Links = p.links(member.ID, config, memberOfKey, now)
		answer.LinkSummary = linkSummary(answer.Links)
	}
}

// answerEnrollments writes every enrollment's answer that changed.
func (r *NetworkReconciler) answerEnrollments(ctx context.Context, pass *networkPass, enrollments []stationv1alpha1.NetworkEnrollment) error {
	for i := range enrollments {
		enrollment := &enrollments[i]
		answer := pass.answers[enrollment.Spec.ClusterID+"/"+enrollment.Name]
		// The report, the node's state and its clock are their writers', who write them
		// with every heartbeat: the answer carries them as they are, and the
		// patch holds the network's fields alone, whatever version the record has.
		answer.Observation, answer.Node, answer.Clock = enrollment.Status.Observation, enrollment.Status.Node, enrollment.Status.Clock
		if reflect.DeepEqual(*answer, enrollment.Status) {
			continue
		}
		base := enrollment.DeepCopy()
		enrollment.Status = *answer
		if err := r.client.Status().Patch(ctx, enrollment, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("answer NetworkEnrollment %s/%s: %w", enrollment.Namespace, enrollment.Name, err)
		}
	}
	return nil
}

// document is a node's configuration as it is served, and its SHA-256.
func document(config network.NodeConfig) (string, string) {
	data, _ := json.Marshal(config)
	digest := sha256.Sum256(data)
	return string(data), hex.EncodeToString(digest[:])
}

func hostNames(declared []stationv1alpha1.SiteNetworkName) []network.HostName {
	var names []network.HostName
	for _, name := range declared {
		names = append(names, network.HostName(name))
	}
	return names
}
