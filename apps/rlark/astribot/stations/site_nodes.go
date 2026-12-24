package stations

import (
	"cmp"
	"context"
	"slices"
	"sort"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// SiteNode is what a scheduler of work (a Fleet Run) needs of one machine: who it is, whether it is there, and the one
// address the other machines reach it at. It carries nothing about what runs on the machine.
type SiteNode struct {
	ClusterID string `json:"cluster_id"`
	NodeName  string `json:"node_name"`
	// NodeUID is the Kubernetes Node's: it changes when the machine is reinstalled or replaced under the name.
	NodeUID string `json:"node_uid"`
	// Phase is Bound, Offline or Conflict; empty until the node's first report.
	Phase string `json:"phase"`
	// Online is the heartbeat alone (the node's agent reported within the last 90 s): a consumer that needs the node
	// reachable checks Tunnel as well.
	Online bool `json:"online"`
	// Tunnel is "verified" when the node reaches every peer that is itself online, "failed" when it does not, "unknown"
	// when it reports no probes.
	Tunnel string `json:"tunnel"`
	// RLarkNode is "ready" when the RLark Node of the same name is Ready.
	RLarkNode    string `json:"rlark_node"`
	LastSeenTime string `json:"last_seen_time,omitempty"`
	// BootTime changes when the machine restarts, also when the restart was
	// too short to show as offline; Reboots counts the changes seen.
	BootTime         string            `json:"boot_time,omitempty"`
	Reboots          int64             `json:"reboots"`
	Labels           map[string]string `json:"labels,omitempty"`
	DeclaredType     string            `json:"declared_type,omitempty"`
	DeclaredModel    string            `json:"declared_model,omitempty"`
	ObservedType     string            `json:"observed_type,omitempty"`
	ObservedModel    string            `json:"observed_model,omitempty"`
	Model            string            `json:"model,omitempty"`
	IdentityVerified string            `json:"identity_verified,omitempty"`
	IdentityReason   string            `json:"identity_reason,omitempty"`
	Network          *SiteNodeNetwork  `json:"network,omitempty"`
	RobotID          string            `json:"robot_id,omitempty"`
	// A robot's cameras as its camera service last wrote them (the annotation rlark.io/cameras, JSON).
	Cameras string `json:"cameras,omitempty"`
	// The node's own record of its tunnel (the annotation rlark.io/link, JSON as in its station-gateway's link.json
	// without rlark), as it last reported it once Station API answered.
	Link string `json:"link,omitempty"`
	// Clock is the node's clock against the management plane's; absent until it was first measured.
	Clock *SiteNodeClock `json:"clock,omitempty"`
}

// SiteNodeClock is how far a node's clock was ahead when it was last measured (through the tunnel, within half of
// RoundTripMS), against the expectation of every node.
type SiteNodeClock struct {
	// State is Aligned, Off (more than MaxOffsetMS) or Unknown (Reason says why).
	State       string  `json:"state"`
	Since       string  `json:"since"`
	Reason      string  `json:"reason,omitempty"`
	Contested   bool    `json:"contested,omitempty"`
	OffsetMS    float64 `json:"offset_ms"`
	RoundTripMS float64 `json:"round_trip_ms"`
	MaxOffsetMS int64   `json:"max_offset_ms"`
	MeasuredAt  string  `json:"measured_at,omitempty"`
}

type SiteNodeNetwork struct {
	State string `json:"state"`
	Site  string `json:"site,omitempty"`
	Role  string `json:"role,omitempty"`
	// Address is the one address every other member reaches the node at.
	Address       string `json:"address,omitempty"`
	TunnelAddress string `json:"tunnel_address,omitempty"`
	// PublicKey is the WireGuard key the node enrolled with.
	PublicKey string `json:"public_key,omitempty"`
	// Links is, for a leaf, what each hub it dials sees of it, and
	// LinkSummary the line to show for them: empty while all are connected.
	Links       []SiteNodeLink `json:"links,omitempty"`
	LinkSummary string         `json:"link_summary,omitempty"`
}

type SiteNodeLink struct {
	Hub string `json:"hub"`
	// State is Connected, Unanswered (the node's requests arrive at the hub
	// and its answers do not get back), Silent (nothing arrives) or Unknown.
	State           string `json:"state"`
	Since           string `json:"since"`
	LatestHandshake string `json:"latest_handshake,omitempty"`
}

// SiteNodes is every unretired site node (NetworkEnrollment) of a cluster with its RLark Node's labels, by name.
func SiteNodes(ctx context.Context, station dynamic.Interface, clusterID, namespace string) ([]SiteNode, error) {
	ofCluster := func(resource schema.GroupVersionResource) dynamic.ResourceInterface {
		return station.Resource(resource).Namespace(namespace)
	}
	enrollments, err := typedobject.ListAll[stationv1alpha1.NetworkEnrollment](ctx, ofCluster(stationresource.NetworkEnrollmentGVR), "NetworkEnrollments")
	if err != nil {
		return nil, err
	}
	nodes, err := typedobject.ListAll[rlarkv1alpha1.Node](ctx, ofCluster(stationresource.RLarkNodeGVR), "Nodes")
	if err != nil {
		return nil, err
	}
	admissions, err := typedobject.ListAll[stationv1alpha1.NodeAdmission](ctx, ofCluster(stationresource.NodeAdmissionGVR), "NodeAdmissions")
	if err != nil {
		return nil, err
	}
	machines, err := typedobject.ListAll[stationv1alpha1.Machine](ctx, station.Resource(stationresource.MachineGVR).Namespace(identity.StationNamespace), "Machines")
	if err != nil {
		return nil, err
	}
	nodeOf, admissionOf := typedobject.ByName(nodes), typedobject.ByName(admissions)
	inCluster := slices.DeleteFunc(machines, func(machine stationv1alpha1.Machine) bool { return machine.Status.ClusterID != clusterID })
	machineOf := typedobject.IndexBy(inCluster, func(machine *stationv1alpha1.Machine) string { return machine.Status.NodeName })
	results := make([]SiteNode, 0, len(enrollments))
	for i := range enrollments {
		enrollment := &enrollments[i]
		if !enrollment.Spec.Retired {
			name := enrollment.Name
			results = append(results, siteNodeOf(clusterID, enrollment, nodeOf[name], admissionOf[name], machineOf[name]))
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].NodeName < results[j].NodeName })
	return results, nil
}

// siteNodeOf is a site node from its record and, where there are, its RLark Node, its NodeAdmission and its Machine.
func siteNodeOf(
	clusterID string, enrollment *stationv1alpha1.NetworkEnrollment, node *rlarkv1alpha1.Node,
	admission *stationv1alpha1.NodeAdmission, machine *stationv1alpha1.Machine,
) SiteNode {
	result := SiteNode{
		ClusterID: clusterID, NodeName: enrollment.Name, NodeUID: enrollment.Spec.NodeUID,
		Tunnel: "unknown", RLarkNode: "unknown",
	}
	if admission != nil && admission.Spec.Machine != nil {
		result.DeclaredType = string(admission.Spec.Machine.Category)
		result.DeclaredModel = admission.Spec.Machine.Model
	}
	if obs := enrollment.Status.Observation; obs != nil && obs.Identity != nil {
		result.ObservedType, result.ObservedModel = obs.Identity.Category, obs.Identity.Model
	}
	if machine != nil {
		result.IdentityVerified, result.IdentityReason = machine.Status.IdentityVerified, machine.Status.IdentityReason
	}
	if node != nil {
		result.Labels = node.Labels
		result.Cameras = node.Annotations[RobotCamerasAnnotation]
		result.Link = node.Annotations[rlarkv1alpha1.NodeLinkAnnotation]
	}
	// Its labels', else as its admission declares it or its machine is observed; the type where no model is known.
	result.Model = cmp.Or(
		result.Labels[stationv1alpha1.RobotModelLabel], result.Labels[rlarkv1alpha1.LabelNodeCategory],
		result.DeclaredModel, result.ObservedModel, result.DeclaredType, result.ObservedType)
	result.RobotID = result.Labels[RobotIDLabel]
	if report := enrollment.Status.Node; report != nil {
		result.takeReport(report)
	}
	if clock := enrollment.Status.Clock; clock != nil {
		// Passed on for display as station-controller wrote it; no metric is labelled with it.
		result.Clock = &SiteNodeClock{
			State: string(clock.State), Since: typedobject.Timestamp(&clock.Since), Reason: clock.Reason, Contested: clock.Contested,
			OffsetMS: float64(clock.OffsetMicroseconds) / 1000, RoundTripMS: float64(clock.RoundTripMicroseconds) / 1000,
			MaxOffsetMS: int64(clock.MaxOffsetMilliseconds), MeasuredAt: typedobject.Timestamp(clock.MeasuredAt),
		}
	}
	// A node without a key is not in the tunnel network.
	if enrollment.Spec.PublicKey != "" {
		result.Network = siteNodeNetworkOf(enrollment)
	}
	return result
}

// takeReport fills in what the node's last report says of it.
func (result *SiteNode) takeReport(report *stationv1alpha1.NetworkEnrollmentNode) {
	result.Phase, result.Reboots = string(report.State), report.Reboots
	result.LastSeenTime, result.BootTime = typedobject.Timestamp(report.LastSeenTime), typedobject.Timestamp(report.BootTime)
	result.Online = report.State == stationv1alpha1.NodeStateBound
	for _, condition := range report.Conditions {
		switch condition.Type {
		case "NetworkVerified":
			result.Tunnel = map[metav1.ConditionStatus]string{"True": "verified", "False": "failed", "Unknown": "unknown"}[condition.Status]
		case "RLarkLinked":
			result.RLarkNode = map[metav1.ConditionStatus]string{"True": "ready", "False": "not-ready", "Unknown": "unknown"}[condition.Status]
		}
	}
}

func siteNodeNetworkOf(enrollment *stationv1alpha1.NetworkEnrollment) *SiteNodeNetwork {
	status := &enrollment.Status
	network := &SiteNodeNetwork{
		State: string(status.Phase), Site: status.Site, Role: status.Role, Address: status.Address,
		TunnelAddress: status.TunnelAddress, PublicKey: enrollment.Spec.PublicKey, LinkSummary: status.LinkSummary,
	}
	for _, link := range status.Links {
		network.Links = append(network.Links, SiteNodeLink{
			Hub: link.Hub, State: string(link.State),
			Since: typedobject.Timestamp(&link.Since), LatestHandshake: typedobject.Timestamp(link.LatestHandshake),
		})
	}
	return network
}
