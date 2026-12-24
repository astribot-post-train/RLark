package stations

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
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
	for _, join := range joins {
		if operation != "" && join.Operation == operation ||
			operation == "" && (join.Generation == "" || join.Generation == strconv.FormatInt(generation, 10)) {
			return join
		}
	}
	return nil
}

// MachineJoinFromNodeJoin projects the join details exposed in the station API.
func MachineJoinFromNodeJoin(join *rlark.NodeJoin) *MachineJoin {
	return &MachineJoin{
		Operation: join.Name, Phase: string(join.Status.Phase), Stage: join.Status.Stage,
		Reason:       join.Annotations["station.rlark.io/join-reason"],
		MachineType:  join.Annotations["station.rlark.io/machine-type"],
		MachineModel: join.Annotations["station.rlark.io/machine-model"],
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
	// RobotModel is the model a Machine of the class is of (NodeClass.Identity); Model is what the class declares.
	RobotModel string `json:"-"`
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
	var machine stationv1alpha1.Machine
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &machine); err != nil {
		log.GetLogger().Error(err, "decode Machine", "name", object.GetName())
	}
	spec, status, entry := machine.Spec, machine.Status, machine.Status.Entry
	admit, identity := ptr.Deref(spec.Admit, stationv1alpha1.MachineAdmit{}), ptr.Deref(status.ObservedIdentity, stationv1alpha1.MachineIdentity{})
	view := Machine{
		Name: machine.Name, Site: spec.Site, NodeClass: spec.NodeClass, Source: spec.Source,
		Phase: string(status.Phase), Problem: status.Problem, Message: status.Message, Serial: status.Serial, BodySerial: status.BodySerial,
		InspectedAt: TimeText(status.InspectedAt), NodeHostKeyFingerprint: status.NodeHostKeyFingerprint, HostKeyFingerprint: entry.HostKeyFingerprint,
		Address: entry.Address, MAC: entry.MAC, LastSeen: TimeText(entry.LastSeen), DiscoveryScanID: entry.DiscoveryScanID,
		Port: int64(entry.Port), HostKeyAlgorithm: entry.HostKeyAlgorithm, Banner: entry.Banner,
		ClusterID: status.ClusterID, NodeName: status.NodeName,
		RequestedBy: admit.RequestedBy, RequestedAt: TimeText(&admit.RequestedAt), AdmitClusterID: admit.ClusterID, Holder: admit.Holder, Offline: admit.Offline,
		Operation:        status.Operation,
		Join:             presentJoin(joins[machine.Name], status.Operation, machine.Generation),
		ObservedIdentity: status.ObservedIdentity,
		IdentityVerified: status.IdentityVerified, IdentityReason: status.IdentityReason,
		MachineModel: cmp.Or(admit.Model, identity.Model),
		MachineType:  cmp.Or(string(admit.Type), identity.Category),
	}
	// A Machine whose station-controller has not projected status.nodeJoin yet shows its join record's.
	if status.NodeJoin != nil {
		view.NodeJoin = &MachineNodeJoin{Phase: status.NodeJoin.Phase, Stage: status.NodeJoin.Stage, Reason: status.NodeJoin.Reason}
	} else if view.Join != nil {
		view.NodeJoin = &MachineNodeJoin{Phase: view.Join.Phase, Stage: view.Join.Stage, Reason: view.Join.Reason}
	}
	view.fillIdentity(classes[view.NodeClass])
	view.judgeRequest()
	return view
}

// fillIdentity tells the type and model where neither its admission nor its node said them: by its join, else its class.
func (view *Machine) fillIdentity(class MachineClass) {
	view.MachineModel = cmp.Or(view.MachineModel, class.RobotModel)
	if view.MachineType == "" && view.Join != nil {
		view.MachineType, view.MachineModel = view.Join.MachineType, view.Join.MachineModel
	}
	classKind := "Unknown"
	if view.NodeClass != "" {
		// A class that does not say its kind is a robot's.
		classKind = cmp.Or(class.Kind, "Robot")
	}
	view.MachineType = cmp.Or(view.MachineType, classKind)
}

// judgeRequest tells whether the request for the Machine is being acted on, and whether it can be admitted now.
//
// A request is acted on from when it is written until the join it starts succeeds or stops; station-controller
// may first read the Machine, and retries a fault that is not the Machine's. One that stands at a problem of the
// Machine's own (a refused password, another key, a taken number) can be made anew, under another class or number.
func (view *Machine) judgeRequest() {
	discovered, requested := view.Phase == "Discovered", view.AdmitClusterID != ""
	retriedByItself := view.Problem == "HubUnreachable" || view.Problem == "InspectFailed"
	refused := discovered && requested && view.Problem != "" && !retriedByItself
	joinEnded := view.Join != nil && slices.Contains([]string{"Succeeded", "Blocked", "Failed"}, view.Join.Phase)
	view.Joining = requested && !refused && !joinEnded && view.Phase != "Joined"

	sound := discovered && view.Problem == ""
	// Read means its entry device let RLark in and the computer behind it answered.
	read := sound && view.InspectedAt != "" && view.NodeHostKeyFingerprint != ""
	joinStopped := view.Phase == "Admitted" && view.Problem != ""
	scannedEntry := view.Address != "" && view.HostKeyFingerprint != "" && view.HostKeyAlgorithm != ""
	unclassified := sound && view.NodeClass == "" && view.Source == "Discovery" && scannedEntry
	known := view.Serial != "" && (read || joinStopped)
	view.Admissible = !view.Joining && (known || unclassified || refused)
}

// TimeText normalises t to UTC RFC3339, or returns "" without one.
func TimeText(t *metav1.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
