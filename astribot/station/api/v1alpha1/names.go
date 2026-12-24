package v1alpha1

// The labels and annotations station-controller shares with Station API and the Gateway.
const (
	// RobotHolderLabel is who drives a robot: "vendor" (its own software; RLark runs nothing on it) or "rlark".
	RobotHolderLabel = "rlark.io/robot-holder"
	RobotHeldVendor  = "vendor"
	RobotHeldRLark   = "rlark"

	RobotModelLabel = "rlark.io/robot-model"
	RobotBodyLabel  = "rlark.io/robot-body"
	// RobotModelS1U is the model whose power, body and cameras RLark knows.
	RobotModelS1U = "s1u"
	// MachineTypeLabel says on a server's Node that it is one.
	MachineTypeLabel = "station.rlark.io/machine-type"
	// StationLabel is the robot Station a node stands at: its number in three digits, or a name. station-controller
	// gives a robot its node's number, and its NodeAdmission keeps it among the machine's own labels.
	StationLabel = "rlark.io/station"

	// RobotPowerStateLabel is, on a robot's Node, what its power is now: the robot's model Addon (s1u-robot) writes
	// it; a node without it is no robot whose power RLark keeps.
	RobotPowerStateLabel = "rlark.io/power-state"
	// RobotPowerLabel is, on a robot's management Node, the power wanted of it (off, powered or ready) and when that
	// was set (milliseconds). The agents carry it to the cluster's Node, where the robot's model Addon converges on it.
	RobotPowerLabel = "rlark.io/robot-power"
	// RobotPowerSetAnnotation says beside it who set it last, and when.
	RobotPowerSetAnnotation = "rlark.io/robot-power-set"
	// PowerOffAnnotation is, on a removal, what its PowerOff stage found.
	PowerOffAnnotation = "station.rlark.io/power-off"

	// MachineLabel is on the NodeOperation that joins a Machine, and on the Server NodeJoin the Gateway makes for it,
	// and names the Machine.
	MachineLabel = "station.rlark.io/machine"
	// MachineRequestAnnotation is, on that NodeOperation, the generation of the Machine it was made for: a request
	// made anew gets a new operation.
	MachineRequestAnnotation = "station.rlark.io/machine-generation"
	// MachineOwnLabelsAnnotation lists, on a NodeAdmission, the labels its machine has values of its own for; the
	// class does not put them back.
	MachineOwnLabelsAnnotation = "station.rlark.io/machine-labels"

	// SelfHealedAnnotation is, on a NodeAdmission, what RLark found of the machine's earlier attempt or earlier node
	// and put right by itself, as the console shows it. Station API and station-controller both write it.
	SelfHealedAnnotation = "station.rlark.io/self-healed"
	// JoinTokenIssuedAnnotation is, on a NodeAdmission, when Station API last gave the machine that redeemed it a
	// token to join its cluster with.
	JoinTokenIssuedAnnotation = "station.rlark.io/join-token-issued-at"
	// SSHJoinUIDAnnotation is, on a NodeAdmission or a NodeOperation, the UID of the NodeJoin (an SSH join attempt) it
	// belongs to.
	SSHJoinUIDAnnotation = "station.rlark.io/ssh-join-uid"
	// EntryHostKeyAnnotation is, on a NodeAdmission and on the member Node, the SSH host key the machine's entry
	// device got when the machine joined.
	EntryHostKeyAnnotation = "rlark.io/entry-host-key"
)

// VendorHolds says whether the labels are of a robot its vendor's software drives.
func VendorHolds(labels map[string]string) bool { return labels[RobotHolderLabel] == RobotHeldVendor }

// RelayTokenNamespace holds the relay token of each site with discovery, on the management plane.
const RelayTokenNamespace = "default"

// RelayTokenSecretName is the Secret of a site's relay token (key "token"), which management-rbac.yaml lets
// station-controller and Station API read by name.
func RelayTokenSecretName(site string) string { return "station-relay-token-" + site }
