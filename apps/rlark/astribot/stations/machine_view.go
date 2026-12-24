package stations

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/objects"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// Machine describes a machine RLark knows of as an administrator reads it: what was
// seen of it and how its join goes. Nothing of any account is in it.
type Machine struct {
	Name         string `json:"name"`
	Site         string `json:"site"`
	NodeClass    string `json:"node_class"`
	MachineType  string `json:"machine_type"`
	MachineModel string `json:"machine_model,omitempty"`
	Source       string `json:"source"`
	// Phase is Discovered (seen, not a node), Admitted (its join is under
	// way) or Joined; Problem names what is wrong with it, if anything.
	Phase   string `json:"phase"`
	Problem string `json:"problem,omitempty"`
	Message string `json:"message,omitempty"`
	Serial  string `json:"serial,omitempty"`
	// BodySerial is the SN of the Machine's body, whose last three digits number it.
	BodySerial string `json:"body_serial,omitempty"`
	// InspectedAt is when RLark last logged in to the Machine's entry device
	// and reached the computer behind it, whose host key is NodeHostKeyFingerprint.
	InspectedAt            string `json:"inspected_at,omitempty"`
	NodeHostKeyFingerprint string `json:"node_host_key_fingerprint,omitempty"`
	HostKeyFingerprint     string `json:"host_key,omitempty"`
	Port                   int64  `json:"port,omitempty"`
	HostKeyAlgorithm       string `json:"host_key_algorithm,omitempty"`
	Banner                 string `json:"banner,omitempty"`
	Address                string `json:"address,omitempty"`
	MAC                    string `json:"mac,omitempty"`
	// LastSeen is when a hub of its site last saw the Machine.
	LastSeen        string `json:"last_seen,omitempty"`
	DiscoveryScanID string `json:"discovery_scan_id,omitempty"`
	ClusterID       string `json:"cluster_id,omitempty"`
	NodeName        string `json:"node_name,omitempty"`
	// Admissible says whether the Machine can be admitted now: one that is
	// not a node, was read and has no problem, or one whose request was refused or join stopped.
	Admissible bool `json:"admissible"`
	// Joining says that an administrator's request for the Machine is being
	// acted on: it is not admitted again until its join succeeds or stops.
	Joining     bool   `json:"joining"`
	RequestedBy string `json:"requested_by,omitempty"`
	RequestedAt string `json:"requested_at,omitempty"`
	// AdmitClusterID is the cluster an administrator admitted the Machine to.
	AdmitClusterID string `json:"admit_cluster_id,omitempty"`
	// Holder is who is to hold the robot, its vendor or RLark: the Node's label says who does now.
	Holder string `json:"holder,omitempty"`
	// Offline is that the robot's return goes on without it: it does not answer.
	Offline bool `json:"offline,omitempty"`
	// Operation is the NodeOperation the phase and the problem are of; a request made anew after it stopped has another.
	Operation string `json:"operation,omitempty"`
	// Join is where the NodeOperation of the administrator's present request
	// stands: why it stopped, when it did, is the Machine's Message; one that
	// succeeded while the Machine is Discovered again made a node removed since,
	// and the request is spent.
	Join             *MachineJoin                     `json:"join,omitempty"`
	NodeJoin         *MachineNodeJoin                 `json:"node_join,omitempty"`
	ObservedIdentity *stationv1alpha1.MachineIdentity `json:"observed_identity,omitempty"`
	IdentityVerified string                           `json:"identity_verified,omitempty"`
	IdentityReason   string                           `json:"identity_reason,omitempty"`
}

type MachineJoin struct {
	Phase string `json:"phase,omitempty"`
	// Stage is the last stage it completed.
	Stage string `json:"stage,omitempty"`
	// Action is the NodeOperation's, Join or Return, and Holder who holds the robot after it; a rejoin has none.
	Action       string `json:"action,omitempty"`
	Holder       string `json:"holder,omitempty"`
	Reason       string `json:"reason,omitempty"`
	MachineType  string `json:"machine_type,omitempty"`
	MachineModel string `json:"machine_model,omitempty"`
	// Operation is the name of its NodeOperation or NodeJoin, Generation the Machine's when that NodeOperation was
	// started ("" of a NodeJoin, which does not say).
	Operation  string `json:"-"`
	Generation string `json:"-"`
}

// presentJoin is the join, among a Machine's, of its present request: the one its status names, or, once its node was
// removed and the status names none, one started for this generation of it. A Machine keeps its earlier joins.
func presentJoin(joins []*MachineJoin, operation string, generation int64) *MachineJoin {
	present := func(join *MachineJoin) bool {
		if operation != "" {
			return join.Operation == operation
		}
		return join.Generation == "" || join.Generation == strconv.FormatInt(generation, 10)
	}
	if i := slices.IndexFunc(joins, present); i >= 0 {
		return joins[i]
	}
	return nil
}

// MachineJoinFromNodeJoin projects the join details exposed in the station API. A NodeJoin is always a server's, joined
// over SSH.
func MachineJoinFromNodeJoin(join *rlark.NodeJoin) *MachineJoin {
	return &MachineJoin{
		Operation: join.Name, Phase: string(join.Status.Phase), Stage: join.Status.Stage,
		Reason: "SSH", MachineType: string(stationv1alpha1.MachineCategoryServer),
		MachineModel: join.Annotations[rlark.NodeJoinModelAnnotation],
	}
}

type MachineNodeJoin struct {
	Phase  string `json:"phase,omitempty"`
	Stage  string `json:"stage,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// MachineClass is what the list shows of a NodeClass: the labels a Machine of
// it gets, whose values an administrator may replace for one Machine, and
// which of its passwords have been entered.
type MachineClass struct {
	Kind                string                 `json:"kind,omitempty"`
	Model               string                 `json:"model,omitempty"`
	Labels              map[string]string      `json:"labels,omitempty"`
	Taints              []string               `json:"taints,omitempty"`
	Naming              map[string]interface{} `json:"naming,omitempty"`
	HasDiscovery        bool                   `json:"hasDiscovery"`
	HostKeyFingerprints []string               `json:"hostKeyFingerprints,omitempty"`
	Access              *MachineClassAccess    `json:"access,omitempty"`
}

type MachineClassAccess struct {
	// Entry is the entry device's password, entered with its secret.
	Entry MachineClassPassword `json:"entry"`
	// Node is the password of the computer that becomes the node.
	Node MachineClassPassword `json:"node"`
	// Sudo is there where the class names another password for sudo.
	Sudo *MachineClassPassword `json:"sudo,omitempty"`
}

// MachineClassPassword is one password of a class as an administrator reads it.
type MachineClassPassword struct {
	Secret     string `json:"secret"`
	Key        string `json:"key"`
	Configured bool   `json:"configured"`
	SetBy      string `json:"set_by,omitempty"`
	SetAt      string `json:"set_at,omitempty"`
}

// MachineView is a Machine as the list shows it, with the join of its
// present request among joins (each Machine's join records, by its name).
func MachineView(object *unstructured.Unstructured, joins map[string][]*MachineJoin, classes map[string]MachineClass) Machine {
	machine, err := objects.Typed[stationv1alpha1.Machine](object)
	if err != nil {
		log.GetLogger().Error(err, "decode Machine", "name", object.GetName())
	}
	spec, status, entry := machine.Spec, machine.Status, machine.Status.Entry
	admit, identity := ptr.Deref(spec.Admit, stationv1alpha1.MachineAdmit{}), ptr.Deref(status.ObservedIdentity, stationv1alpha1.MachineIdentity{})
	view := Machine{
		Name: machine.Name, Site: spec.Site, NodeClass: spec.NodeClass, Source: spec.Source,

		Phase: string(status.Phase), Problem: status.Problem, Message: status.Message,
		ClusterID: status.ClusterID, NodeName: status.NodeName, Operation: status.Operation,

		Serial: status.Serial, BodySerial: status.BodySerial,
		InspectedAt: timeText(status.InspectedAt), NodeHostKeyFingerprint: status.NodeHostKeyFingerprint,
		ObservedIdentity: status.ObservedIdentity, IdentityVerified: status.IdentityVerified, IdentityReason: status.IdentityReason,

		HostKeyFingerprint: entry.HostKeyFingerprint, HostKeyAlgorithm: entry.HostKeyAlgorithm,
		Address: entry.Address, Port: int64(entry.Port), MAC: entry.MAC, Banner: entry.Banner,
		LastSeen: timeText(entry.LastSeen), DiscoveryScanID: entry.DiscoveryScanID,

		RequestedBy: admit.RequestedBy, RequestedAt: timeText(&admit.RequestedAt),
		AdmitClusterID: admit.ClusterID, Holder: admit.Holder, Offline: admit.Offline,

		Join: presentJoin(joins[machine.Name], status.Operation, machine.Generation),
	}
	view.MachineType, view.MachineModel = machineTypeAndModel(admit, identity, spec.NodeClass, classes[spec.NodeClass], view.Join)
	// station-controller says status.nodeJoin of a Server only: a robot's progress is its join record's.
	if status.NodeJoin != nil {
		view.NodeJoin = &MachineNodeJoin{Phase: status.NodeJoin.Phase, Stage: status.NodeJoin.Stage, Reason: status.NodeJoin.Reason}
	} else if view.Join != nil {
		view.NodeJoin = &MachineNodeJoin{Phase: view.Join.Phase, Stage: view.Join.Stage, Reason: view.Join.Reason}
	}
	view.Joining, view.Admissible = view.admission()
	return view
}

// machineTypeAndModel is what the administrator admitted the Machine as, or else what its node reports, or else what
// its join record says; its class names what is left open. A class without a kind is one of robots.
func machineTypeAndModel(admit stationv1alpha1.MachineAdmit, observed stationv1alpha1.MachineIdentity,
	className string, class MachineClass, join *MachineJoin) (machineType, model string) {
	classKind := "Unknown"
	if className != "" {
		classKind = cmp.Or(class.Kind, "Robot")
	}
	machineType = cmp.Or(string(admit.Type), observed.Category)
	if machineType == "" && join != nil {
		return cmp.Or(join.MachineType, classKind), join.MachineModel
	}
	return cmp.Or(machineType, classKind), cmp.Or(admit.Model, observed.Model, ClassModel(class.Model, class.Labels))
}

// admission says whether an administrator's request for the Machine is being acted on, and whether it can be admitted
// now. A request is acted on from when it is written until the join it starts succeeds or stops; station-controller
// may first read the Machine, and retries a fault that is not the Machine's. One that stands at a problem of the
// Machine's own (a refused password, another key, a taken number) can be made anew, under another class or number.
func (m Machine) admission() (joining, admissible bool) {
	joinEnded := m.Join != nil && slices.Contains([]string{"Succeeded", "Blocked", "Failed"}, m.Join.Phase)
	joining = m.AdmitClusterID != "" && !joinEnded
	switch stationv1alpha1.MachinePhase(m.Phase) {
	case stationv1alpha1.MachineDiscovered:
		if m.requestRefused() {
			return false, true
		}
		return joining, !joining && (m.inspected() || m.unrecognised())
	case stationv1alpha1.MachineAdmitted:
		joinStopped := m.Problem != ""
		return joining, !joining && joinStopped && m.Serial != ""
	case stationv1alpha1.MachineJoined:
		return false, false
	}
	return joining, false // station-controller has not judged it yet
}

// requestRefused says whether the request for a discovered machine stands at a problem of the machine's own, one that
// station-controller does not retry.
func (m Machine) requestRefused() bool {
	retried := m.Problem == stationv1alpha1.MachineHubUnreachable || m.Problem == stationv1alpha1.MachineInspectFailed
	return m.AdmitClusterID != "" && m.Problem != "" && !retried
}

// inspected says whether the machine's entry device let RLark in and the computer behind it answered.
func (m Machine) inspected() bool {
	return m.Problem == "" && m.Serial != "" && m.InspectedAt != "" && m.NodeHostKeyFingerprint != ""
}

// unrecognised is a scanned machine of no class, which an administrator may admit by the host key it showed.
func (m Machine) unrecognised() bool {
	return m.NodeClass == "" && m.Source == "Discovery" && m.Problem == "" &&
		m.Address != "" && m.HostKeyFingerprint != "" && m.HostKeyAlgorithm != ""
}

// ClassModel is the robot model a NodeClass declares: spec.model, or its model label.
func ClassModel(model string, labels map[string]string) string {
	return cmp.Or(model, labels[RobotModelLabel])
}

// timeText normalises t to UTC RFC3339, or returns "" without one.
func timeText(t *metav1.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
