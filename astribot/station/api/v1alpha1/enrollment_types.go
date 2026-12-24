package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// NetworkEnrollment is the record of one node: its identity, its latest
// report and its place in the SiteNetwork. Its name is the Node name in the
// namespace mapped to the cluster. station-api writes spec and
// status.observation; station-controller writes the rest of status, and
// spec.nodeUID, systemUUID and retired when the name passes to another Node.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=netenroll
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Site",type=string,JSONPath=`.status.site`
// +kubebuilder:printcolumn:name="Role",type=string,JSONPath=`.status.role`
// +kubebuilder:printcolumn:name="Address",type=string,JSONPath=`.status.address`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.node.state`
// +kubebuilder:printcolumn:name="Reported",type=date,JSONPath=`.status.observation.reportedAt`
type NetworkEnrollment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              NetworkEnrollmentSpec   `json:"spec"`
	Status            NetworkEnrollmentStatus `json:"status,omitempty"`
}

type NetworkEnrollmentSpec struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	ClusterID string `json:"clusterID"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	NodeUID string `json:"nodeUID"`
	// SystemUUID is evidence only: it tells a reinstalled machine from another one.
	// +kubebuilder:validation:MaxLength=128
	SystemUUID string `json:"systemUUID,omitempty"`
	// Retired marks the record of a node that was removed. It has no place
	// in the tunnel until a machine is admitted under the name again.
	Retired bool `json:"retired,omitempty"`
	// PublicKey is the node's WireGuard public key; the private key never
	// leaves the node. Empty for a node that is not in the tunnel.
	// +kubebuilder:validation:MaxLength=44
	PublicKey string `json:"publicKey,omitempty"`
	// Addresses are the node's own addresses as it reported them, the first
	// being the source it uses towards station-api.
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:items:MaxLength=15
	Addresses []string `json:"addresses,omitempty"`
	// ObservedSource is the address station-api saw the request arrive from.
	// It differs from Addresses when the node is behind NAT.
	// +kubebuilder:validation:MaxLength=45
	ObservedSource string `json:"observedSource,omitempty"`
}

// IsOfNode says the record is of the Node instance of this UID, and not of a removed one.
func (s NetworkEnrollmentSpec) IsOfNode(nodeUID string) bool {
	return !s.Retired && s.NodeUID == nodeUID
}

// +kubebuilder:validation:Enum=Pending;Enrolled;Rejected
type NetworkEnrollmentPhase string

const (
	NetworkEnrollmentPending  NetworkEnrollmentPhase = "Pending"
	NetworkEnrollmentEnrolled NetworkEnrollmentPhase = "Enrolled"
	NetworkEnrollmentRejected NetworkEnrollmentPhase = "Rejected"
)

type NetworkEnrollmentStatus struct {
	ObservedGeneration int64                  `json:"observedGeneration,omitempty"`
	Phase              NetworkEnrollmentPhase `json:"phase,omitempty"`
	// Reason explains Pending and Rejected, and an Enrolled node rekeyed by
	// the SiteNetwork, in one line.
	// +kubebuilder:validation:MaxLength=512
	Reason string `json:"reason,omitempty"`
	Site   string `json:"site,omitempty"`
	Role   string `json:"role,omitempty"`
	// Address is the one address every other member reaches this node at.
	Address string `json:"address,omitempty"`
	// TunnelAddress is the node's address inside the tunnel, when it has one.
	TunnelAddress string `json:"tunnelAddress,omitempty"`
	// Config is the document station-gateway reconciles, for PublicKey.
	// +kubebuilder:validation:MaxLength=262144
	Config string `json:"config,omitempty"`
	// ConfigHash is the SHA-256 of Config in hex.
	ConfigHash string `json:"configHash,omitempty"`
	// PublicKey is the key Config was computed for.
	PublicKey string `json:"publicKey,omitempty"`
	// +kubebuilder:validation:MaxItems=16
	Problems []string `json:"problems,omitempty"`
	// Relay is the hub that relays for this Leaf, "<clusterID>/<nodeName>".
	Relay string `json:"relay,omitempty"`
	// Links says, for a Leaf, what each Hub it dials sees of it. A Leaf that
	// has dropped off cannot report anything, so this is the Hubs' account.
	// +kubebuilder:validation:MaxItems=64
	// +listType=map
	// +listMapKey=hub
	Links []NetworkEnrollmentLink `json:"links,omitempty"`
	// LinkSummary is Links in one line a page shows as it is. It is empty
	// while every link is Connected.
	// +kubebuilder:validation:MaxLength=1024
	LinkSummary string `json:"linkSummary,omitempty"`
	// Clock is the node's clock against the management plane's, as the clock reporter last measured it through the tunnel.
	Clock *NodeClock `json:"clock,omitempty"`
	// Observation is station-api's alone: it patches this block and nothing else of status. A robot its
	// vendor holds has no agent to report to station-api: its block is station-controller's (HeldRobotReconciler).
	Observation *NodeObservation `json:"observation,omitempty"`
	// Node is the node reconciler's alone.
	Node *NetworkEnrollmentNode `json:"node,omitempty"`
}

// +kubebuilder:validation:Enum=Aligned;Off;Unknown
type NodeClockState string

const (
	NodeClockAligned NodeClockState = "Aligned"
	// NodeClockOff: the clock is further off than MaxOffsetMilliseconds.
	NodeClockOff NodeClockState = "Off"
	// NodeClockUnknown: the node did not answer, or the management plane's own clock has lost public time.
	NodeClockUnknown NodeClockState = "Unknown"
)

type NodeClock struct {
	State NodeClockState `json:"state"`
	// Since is when State last changed.
	Since metav1.Time `json:"since"`
	// Reason says why State is Unknown.
	// +kubebuilder:validation:MaxLength=256
	Reason string `json:"reason,omitempty"`
	// Contested: State is Unknown because more than one phc2sys sets the node's system clock.
	Contested bool `json:"contested,omitempty"`
	// OffsetMicroseconds is how far the node's clock was ahead at MeasuredAt; the measurement is within half of
	// RoundTripMicroseconds of it.
	OffsetMicroseconds    int64 `json:"offsetMicroseconds"`
	RoundTripMicroseconds int64 `json:"roundTripMicroseconds"`
	// MaxOffsetMilliseconds is the SiteNetwork's expectation State was judged by.
	MaxOffsetMilliseconds int32 `json:"maxOffsetMilliseconds,omitempty"`
	// MeasuredAt is absent while the node has not answered yet.
	MeasuredAt *metav1.Time `json:"measuredAt,omitempty"`
}

// +kubebuilder:validation:Enum=Connected;Unanswered;Silent;Unknown
type NetworkLinkState string

const (
	// NetworkLinkConnected: the Hub completed a handshake with the Leaf in
	// the last three minutes.
	NetworkLinkConnected NetworkLinkState = "Connected"
	// NetworkLinkUnanswered: the Leaf's requests arrive at the Hub and no
	// session forms: the Hub's answers do not get back to it.
	NetworkLinkUnanswered NetworkLinkState = "Unanswered"
	// NetworkLinkSilent: nothing arrives from the Leaf at the Hub.
	NetworkLinkSilent NetworkLinkState = "Silent"
	// NetworkLinkUnknown: the Hub has no current report of the Leaf, so
	// nothing is claimed about it.
	NetworkLinkUnknown NetworkLinkState = "Unknown"
)

type NetworkEnrollmentLink struct {
	// Hub is the member the Leaf dials, "<clusterID>/<nodeName>".
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Hub   string           `json:"hub"`
	State NetworkLinkState `json:"state"`
	// Since is when State last changed.
	Since metav1.Time `json:"since"`
	// LatestHandshake is the last handshake the Hub completed with the Leaf,
	// kept while the link is Unanswered or Silent. A Connected link has a new
	// one every two minutes, in the Hub's status.observation.
	LatestHandshake *metav1.Time `json:"latestHandshake,omitempty"`
	// ReceivedBytes is what the Hub had received from the Leaf at ObservedAt,
	// the Hub's report the next one is compared with: a counter that grows
	// without a handshake is Unanswered. Both are kept only while the
	// handshake is stale, and here so that they outlive the controller.
	// +kubebuilder:validation:Minimum=0
	ReceivedBytes int64        `json:"receivedBytes,omitempty"`
	ObservedAt    *metav1.Time `json:"observedAt,omitempty"`
}

// +kubebuilder:object:root=true
type NetworkEnrollmentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NetworkEnrollment `json:"items"`
}

// +kubebuilder:validation:Enum=Bound;Offline;Conflict;Retired
type NodeState string

const (
	NodeStateBound    NodeState = "Bound"
	NodeStateOffline  NodeState = "Offline"
	NodeStateConflict NodeState = "Conflict"
	NodeStateRetired  NodeState = "Retired"
)

// NetworkEnrollmentNode is what station-controller makes of the node's
// reports (status.node).
type NetworkEnrollmentNode struct {
	State NodeState `json:"state,omitempty"`
	// BootTime is the node's latest reported boot time.
	BootTime     *metav1.Time `json:"bootTime,omitempty"`
	LastSeenTime *metav1.Time `json:"lastSeenTime,omitempty"`
	// Reboots counts the boots seen since the record was made or taken over by another Node.
	// +kubebuilder:validation:Minimum=0
	Reboots int64 `json:"reboots,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}
