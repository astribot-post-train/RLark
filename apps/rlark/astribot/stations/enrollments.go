package stations

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/utils/ptr"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// RobotCamerasAnnotation is the report of a robot's camera service on its Node, as JSON.
const RobotCamerasAnnotation = "rlark.io/cameras"

// DisplayNameAnnotation is a Job's name for people, and on a site node's record its Node's.
const DisplayNameAnnotation = "rlark.io/display-name"

// EnrollmentsWithNodes is every record of the scope, merged with the RLark Node of its namespace and name.
func EnrollmentsWithNodes(
	ctx context.Context, scope dynamic.ResourceInterface, nodesIn func(namespace string) dynamic.ResourceInterface,
) ([]stationv1alpha1.NetworkEnrollment, error) {
	records, err := typedobject.ListAll[stationv1alpha1.NetworkEnrollment](ctx, scope, "NetworkEnrollments")
	if err != nil {
		return nil, err
	}
	nodesOf := map[string]map[string]*rlarkv1alpha1.Node{}
	for i := range records {
		record := &records[i]
		if nodesOf[record.Namespace] == nil {
			nodes, err := typedobject.ListAll[rlarkv1alpha1.Node](ctx, nodesIn(record.Namespace), "Nodes")
			if err != nil {
				return nil, err
			}
			nodesOf[record.Namespace] = typedobject.ByName(nodes)
		}
		if node := nodesOf[record.Namespace][record.Name]; node != nil {
			MergeNode(record, node)
		}
	}
	return records, nil
}

// MergeNode gives a site node's record the labels, annotations (its display name among them) and conditions of its
// RLark Node: the Node's win, and the labels the Node observed on its Kubernetes Node only fill in.
func MergeNode(record *stationv1alpha1.NetworkEnrollment, node *rlarkv1alpha1.Node) {
	labels := map[string]string{}
	maps.Copy(labels, node.Status.ObservedNodeLabels)
	maps.Copy(labels, record.Labels)
	maps.Copy(labels, node.Labels)
	record.Labels = labels

	annotations := map[string]string{}
	maps.Copy(annotations, record.Annotations)
	maps.Copy(annotations, node.Annotations)
	if node.Spec.DisplayName != "" {
		annotations[DisplayNameAnnotation] = node.Spec.DisplayName
	}
	record.Annotations = annotations

	if len(node.Status.Conditions) == 0 {
		return
	}
	report := nodeReport(record)
	report.Conditions = mergeConditions(report.Conditions, node.Status.Conditions)
	record.Status.Node = &report
}

// mergeConditions is conditions with those of over in place of the ones of the same type.
func mergeConditions(conditions, over []metav1.Condition) []metav1.Condition {
	merged := slices.Clone(conditions)
	for _, condition := range over {
		at := slices.IndexFunc(merged, func(had metav1.Condition) bool { return had.Type == condition.Type })
		if at < 0 {
			merged = append(merged, condition)
		} else {
			merged[at] = condition
		}
	}
	return merged
}

// EnrollmentPhase is Retired, or the state the node's report gives it: Unknown before its first.
func EnrollmentPhase(record *stationv1alpha1.NetworkEnrollment) string {
	if record.Spec.Retired {
		return "Retired"
	}
	return cmp.Or(string(nodeReport(record).State), "Unknown")
}

// nodeReport is the node's last report, empty before its first.
func nodeReport(record *stationv1alpha1.NetworkEnrollment) stationv1alpha1.NetworkEnrollmentNode {
	return ptr.Deref(record.Status.Node, stationv1alpha1.NetworkEnrollmentNode{})
}

// AlertSeverity is 3 for a fault, an emergency stop or a failed self-check, 2 for a node that is offline or in
// conflict, 1 for a camera fault or maintenance, else 0.
func AlertSeverity(record *stationv1alpha1.NetworkEnrollment) int {
	power, state := record.Labels[RobotPowerStateLabel], nodeReport(record).State
	selfCheckFailed := record.Labels["rlark.io/self-check-state"] == "failed"
	maintenance := cmp.Or(record.Labels["rlark.io/maintenance-state"], "none")
	switch {
	case power == "fault", power == "estop", selfCheckFailed:
		return 3
	case state == stationv1alpha1.NodeStateConflict, state == stationv1alpha1.NodeStateOffline:
		return 2
	case cameraFault(record.Annotations), maintenance != "none":
		return 1
	}
	return 0
}

// The steps of the camera service's repair that a camera is expected back from (astribot/s1u/device/camera_recovery.py).
const cameraDriverRestarted, cameraUSBReset = 1, 2

// cameraFault is whether the robot's camera service reports a camera stale or absent that it is not repairing.
func cameraFault(annotations map[string]string) bool {
	var report struct {
		Cameras map[string]struct {
			State string `json:"state"`
			Step  int    `json:"step"`
		} `json:"cameras"`
	}
	if json.Unmarshal([]byte(annotations[RobotCamerasAnnotation]), &report) != nil {
		return false
	}
	for _, camera := range report.Cameras {
		inRepair := camera.Step == cameraDriverRestarted || camera.Step == cameraUSBReset
		if !inRepair && (camera.State == "stale" || camera.State == "absent") {
			return true
		}
	}
	return false
}

// enrollmentModel is the kind of machine the console shows: its robot model or node category, else what it reports.
func enrollmentModel(record *stationv1alpha1.NetworkEnrollment) string {
	observation := ptr.Deref(record.Status.Observation, stationv1alpha1.NodeObservation{})
	observed := ptr.Deref(observation.Identity, stationv1alpha1.NodeIdentityObservation{}).Model
	return cmp.Or(record.Labels[stationv1alpha1.RobotModelLabel], record.Labels[rlarkv1alpha1.LabelNodeCategory], observed)
}

// EnrollmentFilter is which site nodes a list keeps and in what order, as the query keys q, phase, model, zone,
// power_state, occupancy, alert_only and sort ask.
type EnrollmentFilter struct {
	text, model, zone, power, occupancy, sortBy string
	phases                                      []string
	alertOnly                                   bool
}

// ParseEnrollmentFilter reads the filter from a request's query; the error names the key with a bad value.
func ParseEnrollmentFilter(query func(key string) string) (EnrollmentFilter, error) {
	value := func(key string) string { return strings.ToLower(strings.TrimSpace(query(key))) }
	alertOnly := value("alert_only")
	filter := EnrollmentFilter{
		text: value("q"), model: value("model"), zone: value("zone"),
		power: value("power_state"), occupancy: value("occupancy"), sortBy: value("sort"),
		alertOnly: alertOnly == "true" || alertOnly == "1",
	}
	switch {
	case !slices.Contains([]string{"", "running", "powered", "off", "alert"}, filter.power):
		return filter, errors.New("invalid power_state")
	case !slices.Contains([]string{"", "occupied", "idle"}, filter.occupancy):
		return filter, errors.New("invalid occupancy")
	case !slices.Contains([]string{"", "alert", "name", "heartbeat"}, filter.sortBy):
		return filter, errors.New("invalid sort")
	}
	for _, phase := range strings.Split(value("phase"), ",") {
		if phase == "" {
			continue
		}
		if !slices.Contains([]string{"bound", "offline", "conflict", "retired"}, phase) {
			return filter, errors.New("invalid phase")
		}
		filter.phases = append(filter.phases, phase)
	}
	return filter, nil
}

// Matches is whether the filter keeps a record that has its Node's metadata (MergeNode).
func (filter EnrollmentFilter) Matches(record *stationv1alpha1.NetworkEnrollment, clusterName string) bool {
	model, zone := strings.ToLower(enrollmentModel(record)), strings.ToLower(record.Status.Site)
	text := strings.ToLower(strings.Join([]string{record.Name, record.Namespace, record.Spec.NodeUID,
		record.Spec.SystemUUID, record.Annotations[DisplayNameAnnotation], record.Labels[StationMarkLabel],
		model, zone, clusterName}, " "))
	occupied := record.Labels[RobotClaimLabel] != ""
	switch {
	case !strings.Contains(text, filter.text), !strings.Contains(model, filter.model), !strings.Contains(zone, filter.zone):
		return false
	case len(filter.phases) > 0 && !slices.Contains(filter.phases, strings.ToLower(EnrollmentPhase(record))):
		return false
	case filter.alertOnly && AlertSeverity(record) == 0:
		return false
	case filter.occupancy != "" && occupied != (filter.occupancy == "occupied"):
		return false
	}
	power := record.Labels[RobotPowerStateLabel]
	switch filter.power {
	case "alert":
		return AlertSeverity(record) == 3
	case "off":
		return power == "off"
	case "running":
		return power == "ready"
	case "powered":
		return power == "powered" || power == "ready"
	}
	return true
}

// Sort orders by name, or by alert severity (the default) or latest heartbeat and then by cluster and name.
func (filter EnrollmentFilter) Sort(records []stationv1alpha1.NetworkEnrollment, clusterNames map[string]string) {
	slices.SortStableFunc(records, func(a, b stationv1alpha1.NetworkEnrollment) int {
		byClusterAndName := cmp.Or(cmp.Compare(clusterNames[a.Namespace], clusterNames[b.Namespace]), cmp.Compare(a.Name, b.Name))
		switch filter.sortBy {
		case "name":
			return cmp.Compare(a.Name, b.Name)
		case "heartbeat":
			return cmp.Or(cmp.Compare(lastSeen(&b), lastSeen(&a)), byClusterAndName)
		default:
			return cmp.Or(cmp.Compare(AlertSeverity(&b), AlertSeverity(&a)), byClusterAndName)
		}
	})
}

func lastSeen(record *stationv1alpha1.NetworkEnrollment) string {
	return stationidentity.Timestamp(nodeReport(record).LastSeenTime)
}
