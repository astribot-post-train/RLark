package gateway

import (
	"cmp"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

var (
	siteNodeGVR           = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "nodes"}
	siteNodeRobotLabel    = "rlark.io/robot-id"
	siteNodeWorkstationID = "rlark.io/workstation-id"
)

// siteNode is the read-only view a scheduler of work (a Fleet Run) needs of
// one machine: who it is, whether it is there, and the one address the other
// machines reach it at. It carries nothing about what runs on the machine.
type siteNode struct {
	ClusterID string `json:"cluster_id"`
	NodeName  string `json:"node_name"`
	// NodeUID is the UID of the Kubernetes Node the record is of: it changes
	// when the machine is reinstalled or replaced under the name.
	NodeUID string `json:"node_uid"`
	// Phase is Bound, Offline or Conflict; empty until the node's first report.
	Phase string `json:"phase"`
	// Online is the heartbeat alone: the node's agent reported within the
	// last 90 s. The three fields after it are separate facts; a consumer
	// that needs the node reachable checks Tunnel as well.
	Online bool `json:"online"`
	// Tunnel is "verified" when the node reaches every peer that is itself
	// online, "failed" when it does not, "unknown" when it reports no probes.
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
	IdentityVerified string            `json:"identity_verified,omitempty"`
	IdentityReason   string            `json:"identity_reason,omitempty"`
	Network          *siteNodeNetwork  `json:"network,omitempty"`
	RobotID          string            `json:"robot_id,omitempty"`
	WorkstationID    string            `json:"workstation_id,omitempty"`
	// A robot's cameras as its camera service last wrote them (the annotation rlark.io/cameras, JSON).
	Cameras string `json:"cameras,omitempty"`
	// The node's own record of its tunnel (the annotation rlark.io/link, JSON as in its station-gateway's link.json
	// without rlark), as it last reported it once Station API answered.
	Link string `json:"link,omitempty"`
	// Clock is the node's clock against the management plane's; absent until it was first measured.
	Clock *siteNodeClock `json:"clock,omitempty"`
}

// siteNodeClock is how far a node's clock was ahead when it was last measured (through the tunnel, within half of
// RoundTripMS), against the expectation of every node.
type siteNodeClock struct {
	// State is Aligned, Off (more than MaxOffsetMS) or Unknown (Reason says why).
	State       string  `json:"state"`
	Since       string  `json:"since"`
	Reason      string  `json:"reason,omitempty"`
	OffsetMS    float64 `json:"offset_ms"`
	RoundTripMS float64 `json:"round_trip_ms"`
	MaxOffsetMS int64   `json:"max_offset_ms"`
	MeasuredAt  string  `json:"measured_at,omitempty"`
}

type siteNodeNetwork struct {
	State string `json:"state"`
	Site  string `json:"site,omitempty"`
	Role  string `json:"role,omitempty"`
	// Address is the one address every other member reaches the node at.
	Address       string `json:"address,omitempty"`
	TunnelAddress string `json:"tunnel_address,omitempty"`
	// PublicKey is the WireGuard public key the node enrolled with; its
	// private key never leaves the machine.
	PublicKey string `json:"public_key,omitempty"`
	// Links is, for a leaf, what each hub it dials sees of it, and
	// LinkSummary the line to show for them: empty while all are connected.
	Links       []siteNodeLink `json:"links,omitempty"`
	LinkSummary string         `json:"link_summary,omitempty"`
}

type siteNodeLink struct {
	Hub string `json:"hub"`
	// State is Connected, Unanswered (the node's requests arrive at the hub
	// and its answers do not get back), Silent (nothing arrives) or Unknown.
	State           string `json:"state"`
	Since           string `json:"since"`
	LatestHandshake string `json:"latest_handshake,omitempty"`
}

func formatMetaTime(t *metav1.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// siteNodes is, for one cluster, every unretired site node (NetworkEnrollment) with its RLark Node's labels, by name.
func (g *Gateway) siteNodes(c *gin.Context, clusterID, namespace string) ([]siteNode, error) {
	ctx := c.Request.Context()
	enrollments, err := listTyped[stationv1alpha1.NetworkEnrollment](ctx, g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	nodes, err := listTyped[rlarkv1alpha1.Node](ctx, g.stationClient.Resource(siteNodeGVR).Namespace(namespace), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	admissions, err := listTyped[stationv1alpha1.NodeAdmission](ctx, g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	machines, err := listTyped[stationv1alpha1.Machine](ctx, g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	nodeOf := map[string]*rlarkv1alpha1.Node{}
	for i := range nodes {
		nodeOf[nodes[i].Name] = &nodes[i]
	}
	admissionOf := map[string]*stationv1alpha1.NodeAdmission{}
	for i := range admissions {
		admissionOf[admissions[i].Name] = &admissions[i]
	}
	machineOf := map[string]*stationv1alpha1.Machine{}
	for i := range machines {
		if machines[i].Status.NodeName != "" && machines[i].Status.ClusterID == clusterID {
			machineOf[machines[i].Status.NodeName] = &machines[i]
		}
	}
	results := make([]siteNode, 0, len(enrollments))
	for i := range enrollments {
		enrollment := &enrollments[i]
		if !enrollment.Spec.Retired {
			results = append(results, siteNodeOf(clusterID, enrollment, nodeOf[enrollment.Name], admissionOf[enrollment.Name], machineOf[enrollment.Name]))
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].NodeName < results[j].NodeName })
	return results, nil
}

// siteNodeOf is a site node from its record and, where there are, its RLark Node, its NodeAdmission and its Machine.
func siteNodeOf(clusterID string, enrollment *stationv1alpha1.NetworkEnrollment, node *rlarkv1alpha1.Node, admission *stationv1alpha1.NodeAdmission, machine *stationv1alpha1.Machine) siteNode {
	result := siteNode{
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
		if obs := machine.Status.ObservedIdentity; obs != nil {
			result.ObservedType = cmp.Or(obs.Category, result.ObservedType)
			result.ObservedModel = cmp.Or(obs.Model, result.ObservedModel)
		}
		result.IdentityVerified, result.IdentityReason = machine.Status.IdentityVerified, machine.Status.IdentityReason
	}
	if node != nil {
		result.Labels, result.Cameras, result.Link = node.Labels, node.Annotations[stations.RobotCamerasAnnotation], node.Annotations[rlarkv1alpha1.NodeLinkAnnotation]
	}
	result.RobotID, result.WorkstationID = result.Labels[siteNodeRobotLabel], result.Labels[siteNodeWorkstationID]
	if report := enrollment.Status.Node; report != nil {
		result.takeReport(report)
	}
	if clock := enrollment.Status.Clock; clock != nil {
		// Passed on for display as station-controller wrote it; no metric is labelled with it.
		result.Clock = &siteNodeClock{
			State: string(clock.State), Since: formatMetaTime(&clock.Since), Reason: clock.Reason,
			OffsetMS: float64(clock.OffsetMicroseconds) / 1000, RoundTripMS: float64(clock.RoundTripMicroseconds) / 1000,
			MaxOffsetMS: int64(clock.MaxOffsetMilliseconds), MeasuredAt: formatMetaTime(clock.MeasuredAt),
		}
	}
	// A node without a key is not in the tunnel network.
	if enrollment.Spec.PublicKey != "" {
		result.Network = siteNodeNetworkOf(enrollment)
	}
	return result
}

// takeReport fills in what the node's last report says of it.
func (result *siteNode) takeReport(report *stationv1alpha1.NetworkEnrollmentNode) {
	result.Phase, result.Reboots = string(report.State), report.Reboots
	result.LastSeenTime, result.BootTime = formatMetaTime(report.LastSeenTime), formatMetaTime(report.BootTime)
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

func siteNodeNetworkOf(enrollment *stationv1alpha1.NetworkEnrollment) *siteNodeNetwork {
	status := &enrollment.Status
	network := &siteNodeNetwork{
		State: string(status.Phase), Site: status.Site, Role: status.Role, Address: status.Address,
		TunnelAddress: status.TunnelAddress, PublicKey: enrollment.Spec.PublicKey, LinkSummary: status.LinkSummary,
	}
	for _, link := range status.Links {
		network.Links = append(network.Links, siteNodeLink{
			Hub: link.Hub, State: string(link.State), Since: formatMetaTime(&link.Since), LatestHandshake: formatMetaTime(link.LatestHandshake),
		})
	}
	return network
}

// siteNodesOfRequest resolves cluster_id and lists that cluster's site nodes.
func (g *Gateway) siteNodesOfRequest(c *gin.Context) ([]siteNode, bool) {
	clusterID, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return nil, false
	}
	results, err := g.siteNodes(c, clusterID, namespace)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Station API request failed")
		return nil, false
	}
	c.Header("Cache-Control", "no-store")
	return results, true
}

// handleListSiteNodes answers GET /api/v1/site-nodes?cluster_id=&label=key=value:
// every site node of a cluster in one call, optionally those carrying a label.
func (g *Gateway) handleListSiteNodes(c *gin.Context) {
	results, ok := g.siteNodesOfRequest(c)
	if !ok {
		return
	}
	if key, value, found := strings.Cut(c.Query("label"), "="); found {
		results = slices.DeleteFunc(results, func(result siteNode) bool { return result.Labels[key] != value })
	}
	c.JSON(http.StatusOK, gin.H{"items": results})
}

// handleGetSiteNode answers GET /api/v1/site-nodes/:name?cluster_id=. It is a
// lookup by Node name: callers keep the name in their own configuration and
// read everything else here.
func (g *Gateway) handleGetSiteNode(c *gin.Context) {
	results, ok := g.siteNodesOfRequest(c)
	if !ok {
		return
	}
	index := slices.IndexFunc(results, func(result siteNode) bool { return result.NodeName == c.Param("name") })
	if index < 0 {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "site node not found")
		return
	}
	c.JSON(http.StatusOK, results[index])
}
