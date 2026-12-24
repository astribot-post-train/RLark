package stations

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

const (
	stationLabelRefused   = "a robot's Station (label " + stationv1alpha1.StationLabel + ") is set with PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/station"
	stationNameDescriptor = "station must be three digits, as 336, or S followed by two or three digits, as S01"
)

var stationNamePattern = regexp.MustCompile(`^([0-9]{3}|S[0-9]{2,3})$`)

// setName answers PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/station: the Station a robot stands at, unique in its
// cluster. The node's NodeAdmission takes it as the machine's own label, so that its NodeClass keeps it and a machine
// joined again is at the same Station, and the RLark Node carries it at once. A robot without a NodeAdmission has no
// Station (409). Every call is in the audit log with its actor.
func (r ControlRoutes) setName(c *gin.Context) {
	var request struct {
		Station string `json:"station"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || !stationNamePattern.MatchString(request.Station) {
		r.RespondError(c, refuse.Malformed(stationNameDescriptor))
		return
	}
	ctx, name, namespace := c.Request.Context(), c.Param("name"), c.Query("namespace")
	was, err := r.keepStation(ctx, namespace, name, request.Station)
	if err != nil {
		r.RespondError(c, err)
		return
	}
	labels := map[string]string{stationv1alpha1.StationLabel: request.Station}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"labels": labels}})
	node, err := r.PatchNode(ctx, namespace, name, patch)
	r.answerWrite(c, "robot station", nodeWrite{audit: []any{"was", was, "now", request.Station}}, node, err)
}

// keepStation writes station as the robot's NodeAdmission's own label, unless another Node or NodeAdmission has it, and
// returns the one the robot's Node still has.
func (r ControlRoutes) keepStation(ctx context.Context, namespace, name, station string) (was string, err error) {
	node, err := r.GetNode(ctx, namespace, name)
	if err != nil {
		return "", err
	}
	if refused := notRobot(node); refused != nil {
		return "", refused
	}
	others, err := r.ListNodes(ctx, namespace, metav1.ListOptions{LabelSelector: stationv1alpha1.StationLabel + "=" + station})
	if err != nil {
		return "", err
	}
	admissions := r.Admissions(namespace)
	list, err := typedobject.List[stationv1alpha1.NodeAdmission](ctx, admissions, metav1.ListOptions{})
	if err != nil {
		return "", refuse.Unavailable("NodeAdmission request failed")
	}
	if holder := stationHolder(name, station, others.Items, list); holder != "" {
		return "", refuse.Conflict(station + " is the Station of " + holder)
	}
	index := slices.IndexFunc(list, func(admission stationv1alpha1.NodeAdmission) bool { return admission.Name == name })
	if index < 0 {
		// The admissions are where the station-controller sees which Stations are taken.
		return "", refuse.Conflict(name + " has no NodeAdmission to keep its Station")
	}
	_, err = admissions.Patch(ctx, name, types.MergePatchType, stationAdmissionPatch(list[index], station), metav1.PatchOptions{})
	if apierrors.IsConflict(err) {
		return "", refuse.Conflict("the admission changed meanwhile; try again")
	}
	if err != nil {
		return "", refuse.Unavailable("NodeAdmission request failed")
	}
	return node.Labels[stationv1alpha1.StationLabel], nil
}

// stationAdmissionPatch makes station one of the admission's own labels, at the version that was read.
func stationAdmissionPatch(admission stationv1alpha1.NodeAdmission, station string) []byte {
	const ownLabels = stationv1alpha1.MachineOwnLabelsAnnotation
	own := strings.FieldsFunc(admission.Annotations[ownLabels], func(r rune) bool { return r == ',' })
	if !slices.Contains(own, stationv1alpha1.StationLabel) {
		own = append(own, stationv1alpha1.StationLabel)
		slices.Sort(own)
	}
	patch, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"resourceVersion": admission.ResourceVersion, "annotations": map[string]string{ownLabels: strings.Join(own, ",")},
		},
		"spec": map[string]any{"labels": map[string]string{stationv1alpha1.StationLabel: station}},
	})
	return patch
}

// stationHolder names the other Node or NodeAdmission that has station, or "".
func stationHolder(name, station string, nodes []rlarkv1alpha1.Node, admissions []stationv1alpha1.NodeAdmission) string {
	for _, node := range nodes {
		if node.Name != name {
			return node.Name
		}
	}
	for _, admission := range admissions {
		if admission.Name != name && admission.Spec.Labels[stationv1alpha1.StationLabel] == station {
			return admission.Name
		}
	}
	return ""
}
