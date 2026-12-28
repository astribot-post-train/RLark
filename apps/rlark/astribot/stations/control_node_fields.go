package stations

import (
	"encoding/json"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// controlFields are the Node labels and annotations only the station routes write, in the order a
// generic write is checked, with the refusal it gets.
var controlFields = []struct {
	annotation   bool
	key, refused string
}{
	{false, stationv1alpha1.RobotPowerLabel, robotPowerRefused},
	{false, RobotClaimLabel, robotClaimRefused},
	{true, RobotClaimSetAnnotation, robotClaimRefused},
	{true, RobotRestartAnnotation, robotRestartRefused},
	{false, RobotPlaceLabel, robotPlaceRefused},
	{false, CalibratedLabel, calibrationRefused},
	{true, CalibrationAnnotation, calibrationRefused},
	{false, StationMarkLabel, stationMarkRefused},
	{true, StationMarkAnnotation, stationMarkRefused},
	{false, stationv1alpha1.StationLabel, stationLabelRefused},
}

// ControlUpdateConflict reports attempts to change station fields in a Node replacement.
func ControlUpdateConflict(existing metav1.Object, body []byte) string {
	labels, annotations := writtenMetadata(body)
	for _, field := range controlFields {
		written, current := labels, existing.GetLabels()
		if field.annotation {
			written, current = annotations, existing.GetAnnotations()
		}
		if ptr.Deref(written[field.key], "") != current[field.key] {
			return field.refused
		}
	}
	return ""
}

// ControlPatchConflict reports station fields named by a generic Node patch.
func ControlPatchConflict(body []byte) string {
	labels, annotations := writtenMetadata(body)
	for _, field := range controlFields {
		written := labels
		if field.annotation {
			written = annotations
		}
		if _, named := written[field.key]; named {
			return field.refused
		}
	}
	return ""
}

// writtenMetadata reads a Node patch's or new object's labels and annotations; a nil value takes the key away.
func writtenMetadata(body []byte) (labels, annotations map[string]*string) {
	var object struct {
		Metadata struct {
			Labels      map[string]*string `json:"labels"`
			Annotations map[string]*string `json:"annotations"`
		} `json:"metadata"`
	}
	_ = json.Unmarshal(body, &object)
	return object.Metadata.Labels, object.Metadata.Annotations
}
