package stations

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

const (
	// StationLabel is the robot Station a node stands at. The station-controller gives a robot its node's
	// number when it admits the machine, and its NodeAdmission keeps it among the machine's own labels.
	StationLabel          = "rlark.io/station"
	AdmissionOwnLabels    = "station.rlark.io/machine-labels"
	stationLabelRefused   = "a robot's Station (label " + StationLabel + ") is set with PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/station"
	stationNameDescriptor = "station must be three digits, as 336, or S followed by two or three digits, as S01"
)

var stationNamePattern = regexp.MustCompile(`^([0-9]{3}|S[0-9]{2,3})$`)

// setName answers PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/station:
// the Station a robot stands at, unique in its cluster. The node's
// NodeAdmission takes it as the machine's own label, so that its NodeClass
// keeps it and a machine joined again is at the same Station, and the RLark
// Node carries it at once. A robot without a NodeAdmission has no Station (409).
// Every call is in the audit log with its actor.
func (r ControlRoutes) setName(c *gin.Context) {
	var request struct {
		Station string `json:"station"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || !stationNamePattern.MatchString(request.Station) {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, stationNameDescriptor)
		return
	}
	ctx, name, namespace := c.Request.Context(), c.Param("name"), c.Query("namespace")
	existing, err := r.GetNode(ctx, namespace, name)
	if err != nil {
		r.RespondKubeError(c, err.Error(), err)
		return
	}
	was := existing.GetLabels()[StationLabel]
	if existing.GetLabels()["rlark.io/robot-id"] == "" {
		r.RespondError(c, http.StatusBadRequest, InvalidRequest, "the node is not a robot")
		return
	}
	if !r.keepStation(c, namespace, name, request.Station) {
		return
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"labels": map[string]string{StationLabel: request.Station}}})
	result, err := r.PatchNode(ctx, namespace, name, patch)
	log.FromContext(ctx).WithName("audit").Info("robot station", "actor", r.Actor(c), "namespace", namespace, "node", name,
		"was", was, "now", request.Station, "set", err == nil)
	if err != nil {
		r.RespondWriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// keepStation writes station as the robot's NodeAdmission's own label, unless another Node or NodeAdmission has it, or
// answers the request itself and says false.
func (r ControlRoutes) keepStation(c *gin.Context, namespace, name, station string) bool {
	ctx := c.Request.Context()
	others, err := r.ListNodes(ctx, namespace, metav1.ListOptions{LabelSelector: StationLabel + "=" + station})
	if err != nil {
		r.RespondKubeError(c, err.Error(), err)
		return false
	}
	admissions := r.Admissions(namespace)
	listed, err := admissions.List(ctx, metav1.ListOptions{})
	var list stationv1alpha1.NodeAdmissionList
	if err == nil {
		err = runtime.DefaultUnstructuredConverter.FromUnstructured(listed.UnstructuredContent(), &list)
	}
	if err != nil {
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, "NodeAdmission request failed")
		return false
	}
	if holder := stationHolder(name, station, others.Items, list.Items); holder != "" {
		r.RespondError(c, http.StatusConflict, Conflict, station+" is the Station of "+holder)
		return false
	}
	index := slices.IndexFunc(list.Items, func(admission stationv1alpha1.NodeAdmission) bool { return admission.Name == name })
	if index < 0 {
		// The admissions are where the station-controller sees which Stations are taken.
		r.RespondError(c, http.StatusConflict, Conflict, name+" has no NodeAdmission to keep its Station")
		return false
	}
	if _, err := admissions.Patch(ctx, name, types.MergePatchType, stationAdmissionPatch(list.Items[index], station), metav1.PatchOptions{}); apierrors.IsConflict(err) {
		r.RespondError(c, http.StatusConflict, Conflict, "the admission changed meanwhile; try again")
		return false
	} else if err != nil {
		r.RespondError(c, http.StatusBadGateway, UpstreamUnavailable, "NodeAdmission request failed")
		return false
	}
	return true
}

// stationAdmissionPatch makes station one of the admission's own labels, at the version that was read.
func stationAdmissionPatch(admission stationv1alpha1.NodeAdmission, station string) []byte {
	own := strings.FieldsFunc(admission.Annotations[AdmissionOwnLabels], func(r rune) bool { return r == ',' })
	if !slices.Contains(own, StationLabel) {
		own = append(own, StationLabel)
		slices.Sort(own)
	}
	patch, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{"resourceVersion": admission.ResourceVersion, "annotations": map[string]string{AdmissionOwnLabels: strings.Join(own, ",")}},
		"spec":     map[string]any{"labels": map[string]string{StationLabel: station}},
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
		if admission.Name != name && admission.Spec.Labels[StationLabel] == station {
			return admission.Name
		}
	}
	return ""
}
