package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// pageOptions is a list request's page: limit (1 to 500, else the default) and continue. On a bad limit it has
// answered.
func pageOptions(c *gin.Context, limit int64) (metav1.ListOptions, bool) {
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 1 || parsed > 500 {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "limit must be between 1 and 500")
			return metav1.ListOptions{}, false
		}
		limit = parsed
	}
	return metav1.ListOptions{Limit: limit, Continue: c.Query("continue")}, true
}

// handleListStations answers GET /api/v1/station/stations: the site nodes (NetworkEnrollments) of one cluster, or of
// all without cluster_id, each without its network document. A filter or sort reads them all (handleFilteredStations).
func (g *Gateway) handleListStations(c *gin.Context) {
	for _, key := range []string{"q", "phase", "model", "zone", "power_state", "occupancy", "alert_only", "sort"} {
		if _, ok := c.GetQuery(key); ok {
			g.handleFilteredStations(c)
			return
		}
	}
	options, ok := pageOptions(c, 200)
	if !ok {
		return
	}
	scope, ok := g.stationScope(c)
	if !ok {
		return
	}
	records, err := scope.List(c.Request.Context(), options)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Station API request failed")
		return
	}
	for i := range records.Items {
		unstructured.RemoveNestedField(records.Items[i].Object, "status", "config")
	}
	c.JSON(http.StatusOK, gin.H{"items": records.Items, "continue": records.GetContinue()})
}

func listAllStations(ctx context.Context, resource dynamic.ResourceInterface) ([]unstructured.Unstructured, error) {
	var all []unstructured.Unstructured
	continueToken := ""
	for {
		page, err := resource.List(ctx, metav1.ListOptions{Limit: 500, Continue: continueToken})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		continueToken = page.GetContinue()
		if continueToken == "" {
			return all, nil
		}
	}
}

// stationAlertSeverity is 3 for a fault, an emergency stop or a failed self-check, 2 for a node that is offline or in
// conflict, 1 for a camera fault or maintenance, else 0.
func stationAlertSeverity(record *stationv1alpha1.NetworkEnrollment) int {
	labels := record.Labels
	var state stationv1alpha1.NodeState
	if record.Status.Node != nil {
		state = record.Status.Node.State
	}
	selfCheckFailed := labels["rlark.io/self-check-state"] == "failed" || stationConditionFalse(record, "SelfCheck")
	power := labels[stations.RobotPowerStateLabel]
	if power == "fault" || power == "estop" || selfCheckFailed {
		return 3
	}
	if state == stationv1alpha1.NodeStateConflict || state == stationv1alpha1.NodeStateOffline {
		return 2
	}
	if stationCameraFault(record.Annotations) || labels["rlark.io/maintenance-state"] != "" && labels["rlark.io/maintenance-state"] != "none" {
		return 1
	}
	return 0
}

func stationPhase(record *stationv1alpha1.NetworkEnrollment) string {
	if record.Spec.Retired {
		return "Retired"
	}
	if record.Status.Node != nil {
		switch record.Status.Node.State {
		case stationv1alpha1.NodeStateBound, stationv1alpha1.NodeStateOffline, stationv1alpha1.NodeStateConflict, stationv1alpha1.NodeStateRetired:
			return string(record.Status.Node.State)
		}
	}
	return "Unknown"
}

func stationConditionFalse(record *stationv1alpha1.NetworkEnrollment, conditionType string) bool {
	if record.Status.Node == nil {
		return false
	}
	return slices.ContainsFunc(record.Status.Node.Conditions, func(condition metav1.Condition) bool {
		return condition.Type == conditionType && condition.Status == metav1.ConditionFalse
	})
}

// stationCameraFault is whether the robot's camera service reports a camera stale or absent outside its start-up steps.
func stationCameraFault(annotations map[string]string) bool {
	var report struct {
		Cameras map[string]struct {
			State string `json:"state"`
			Step  int    `json:"step"`
		} `json:"cameras"`
	}
	if json.Unmarshal([]byte(annotations[siteNodeCameras]), &report) != nil {
		return false
	}
	for _, camera := range report.Cameras {
		if (camera.State == "stale" || camera.State == "absent") && camera.Step != 1 && camera.Step != 2 {
			return true
		}
	}
	return false
}

func stationMetaModel(record *stationv1alpha1.NetworkEnrollment) string {
	observed := ""
	if obs := record.Status.Observation; obs != nil && obs.Identity != nil {
		observed = obs.Identity.Model
	}
	return cmp.Or(record.Labels["rlark.io/robot-model"], record.Labels["rlark.io/node-category"], observed)
}

// stationScope is the NetworkEnrollments of the request's cluster_id, or of every cluster without one. On failure it
// has answered.
func (g *Gateway) stationScope(c *gin.Context) (dynamic.ResourceInterface, bool) {
	resource := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR)
	clusterID := c.Query("cluster_id")
	if clusterID == "" {
		return resource, true
	}
	namespace, err := g.stationNamespace(c, clusterID)
	return resource.Namespace(namespace), err == nil
}

// enrichStationNodes gives each record the labels, annotations (its display name among them) and conditions of its
// RLark Node of the same name: the Node's win, and the labels the Node observed on its Kubernetes Node only fill in.
func enrichStationNodes(c *gin.Context, client dynamic.Interface, items []stationv1alpha1.NetworkEnrollment) error {
	namespaces := map[string]bool{}
	for i := range items {
		namespaces[items[i].Namespace] = true
	}
	nodes := map[string]rlarkv1alpha1.Node{}
	for namespace := range namespaces {
		raw, err := listAllStations(c.Request.Context(), client.Resource(stationidentity.RLarkNodeGVR).Namespace(namespace))
		if err != nil {
			return err
		}
		list, err := typedobject.DecodeAll[rlarkv1alpha1.Node](raw)
		if err != nil {
			return err
		}
		for _, node := range list {
			nodes[namespace+"/"+node.Name] = node
		}
	}
	for i := range items {
		item := &items[i]
		node, ok := nodes[item.Namespace+"/"+item.Name]
		if !ok {
			continue
		}
		labels := map[string]string{}
		maps.Copy(labels, node.Status.ObservedNodeLabels)
		maps.Copy(labels, item.Labels)
		maps.Copy(labels, node.Labels)
		item.Labels = labels
		annotations := map[string]string{}
		maps.Copy(annotations, item.Annotations)
		maps.Copy(annotations, node.Annotations)
		if node.Spec.DisplayName != "" {
			annotations["rlark.io/display-name"] = node.Spec.DisplayName
		}
		item.Annotations = annotations
		if len(node.Status.Conditions) > 0 {
			if item.Status.Node == nil {
				item.Status.Node = &stationv1alpha1.NetworkEnrollmentNode{}
			}
			byType := map[string]metav1.Condition{}
			for _, condition := range append(item.Status.Node.Conditions, node.Status.Conditions...) {
				byType[condition.Type] = condition
			}
			item.Status.Node.Conditions = slices.Collect(maps.Values(byType))
		}
	}
	return nil
}

// stationRecords is every record of the request's scope, enriched, and the clusters' names by namespace. On failure it
// has answered.
func (g *Gateway) stationRecords(c *gin.Context) ([]stationv1alpha1.NetworkEnrollment, map[string]string, bool) {
	scope, ok := g.stationScope(c)
	if !ok {
		return nil, nil, false
	}
	clusters, err := g.registeredClusters(c.Request.Context())
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Cluster API request failed")
		return nil, nil, false
	}
	names := map[string]string{}
	for _, cluster := range clusters {
		names[cluster.Spec.AgentNamespace] = cmp.Or(cluster.Spec.DisplayName, cluster.Name)
	}
	raw, err := listAllStations(c.Request.Context(), scope)
	var items []stationv1alpha1.NetworkEnrollment
	if err == nil {
		items, err = typedobject.DecodeAll[stationv1alpha1.NetworkEnrollment](raw)
	}
	if err == nil {
		err = enrichStationNodes(c, g.stationClient, items)
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Station API request failed")
		return nil, nil, false
	}
	return items, names, true
}

// stationFilter is what GET /api/v1/station/stations?q=&phase=&model=&zone=&power_state=&occupancy=&alert_only= keeps.
type stationFilter struct {
	query, model, zone, power, occupancy string
	phases                               map[string]bool
	alertOnly                            bool
}

// parseStationFilter reads the filter and sort of the request. On a bad value it has answered.
func parseStationFilter(c *gin.Context) (filter stationFilter, sortBy string, ok bool) {
	query := func(key string) string { return strings.ToLower(strings.TrimSpace(c.Query(key))) }
	for key, allowed := range map[string][]string{"power_state": {"running", "powered", "off", "alert"}, "occupancy": {"occupied", "idle"}, "sort": {"alert", "name", "heartbeat"}} {
		if value := query(key); value != "" && !slices.Contains(allowed, value) {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid "+key)
			return filter, "", false
		}
	}
	filter = stationFilter{query: query("q"), model: query("model"), zone: query("zone"), power: query("power_state"), occupancy: query("occupancy"),
		phases: map[string]bool{}, alertOnly: query("alert_only") == "true" || query("alert_only") == "1"}
	for _, phase := range strings.Split(query("phase"), ",") {
		if phase == "" {
			continue
		}
		if !slices.Contains([]string{"bound", "offline", "conflict", "retired"}, phase) {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid phase")
			return filter, "", false
		}
		filter.phases[phase] = true
	}
	return filter, query("sort"), true
}

func (filter stationFilter) matches(item *stationv1alpha1.NetworkEnrollment, clusterName string) bool {
	labels := item.Labels
	model, zone := strings.ToLower(stationMetaModel(item)), strings.ToLower(item.Status.Site)
	text := strings.ToLower(strings.Join([]string{item.Name, item.Namespace, item.Spec.NodeUID,
		item.Spec.SystemUUID, item.Annotations["rlark.io/display-name"], labels["rlark.io/station-mark"],
		model, zone, clusterName}, " "))
	if !strings.Contains(text, filter.query) || !strings.Contains(model, filter.model) || !strings.Contains(zone, filter.zone) {
		return false
	}
	if len(filter.phases) > 0 && !filter.phases[strings.ToLower(stationPhase(item))] {
		return false
	}
	severity := stationAlertSeverity(item)
	if filter.alertOnly && severity == 0 {
		return false
	}
	if filter.occupancy != "" && (filter.occupancy == "occupied") != (labels[stations.RobotClaimLabel] != "") {
		return false
	}
	power := labels[stations.RobotPowerStateLabel]
	switch filter.power {
	case "alert":
		return severity >= 3
	case "off":
		return power == "off"
	case "running":
		return power == "ready"
	case "powered":
		return power == "powered" || power == "ready"
	}
	return true
}

func stationLastSeen(record *stationv1alpha1.NetworkEnrollment) string {
	if record.Status.Node == nil {
		return ""
	}
	return stationidentity.Timestamp(record.Status.Node.LastSeenTime)
}

// sortStations orders by name, or by alert severity (the default) or latest heartbeat and then by cluster and name.
func sortStations(items []stationv1alpha1.NetworkEnrollment, sortBy string, clusterNames map[string]string) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := &items[i], &items[j]
		switch sortBy {
		case "name":
			return a.Name < b.Name
		case "heartbeat":
			if x, y := stationLastSeen(a), stationLastSeen(b); x != y {
				return x > y
			}
		default:
			if x, y := stationAlertSeverity(a), stationAlertSeverity(b); x != y {
				return x > y
			}
		}
		if x, y := clusterNames[a.Namespace], clusterNames[b.Namespace]; x != y {
			return x < y
		}
		return a.Name < b.Name
	})
}

func (g *Gateway) handleFilteredStations(c *gin.Context) {
	filter, sortBy, ok := parseStationFilter(c)
	if !ok {
		return
	}
	options, ok := pageOptions(c, 200)
	if !ok {
		return
	}
	offset, err := strconv.Atoi(cmp.Or(options.Continue, "0"))
	if err != nil || offset < 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid continue")
		return
	}
	items, clusterNames, ok := g.stationRecords(c)
	if !ok {
		return
	}
	matched := slices.DeleteFunc(items, func(item stationv1alpha1.NetworkEnrollment) bool {
		return !filter.matches(&item, clusterNames[item.Namespace])
	})
	sortStations(matched, sortBy, clusterNames)
	start := min(offset, len(matched))
	end := min(start+int(options.Limit), len(matched))
	for i := start; i < end; i++ {
		matched[i].Status.Config = ""
	}
	next := ""
	if end < len(matched) {
		next = strconv.Itoa(end)
	}
	c.JSON(http.StatusOK, gin.H{"items": matched[start:end], "continue": next, "totalMatched": len(matched)})
}

type stationClusterSummary struct {
	ClusterID   string `json:"clusterId"`
	Namespace   string `json:"namespace"`
	Total       int    `json:"total"`
	Robots      int    `json:"robots"`
	Bound       int    `json:"bound"`
	Offline     int    `json:"offline"`
	Conflict    int    `json:"conflict"`
	Alerts      int    `json:"alerts"`
	DriverReady int    `json:"driverReady"`
	CameraFault int    `json:"cameraFault"`
	Occupied    int    `json:"occupied"`
}

// add counts one site node of the cluster.
func (cluster *stationClusterSummary) add(item *stationv1alpha1.NetworkEnrollment) {
	labels, phase := item.Labels, stationPhase(item)
	cluster.Total++
	if labels["rlark.io/robot-model"] != "" || labels["rlark.io/node-category"] == "robot" {
		cluster.Robots++
	}
	switch phase {
	case "Bound":
		cluster.Bound++
	case "Offline":
		cluster.Offline++
	case "Conflict":
		cluster.Conflict++
	}
	if stationAlertSeverity(item) > 0 {
		cluster.Alerts++
	}
	if labels[stations.RobotPowerStateLabel] == "ready" {
		cluster.DriverReady++
	}
	if stationCameraFault(item.Annotations) {
		cluster.CameraFault++
	}
	if labels[stations.RobotClaimLabel] != "" {
		cluster.Occupied++
	}
}

type stationSummary struct {
	Total       int                     `json:"total"`
	Robots      int                     `json:"robots"`
	OtherNodes  int                     `json:"otherNodes"`
	ByPhase     map[string]int          `json:"byPhase"`
	Alerts      int                     `json:"alerts"`
	DriverReady int                     `json:"driverReady"`
	CameraFault int                     `json:"cameraFault"`
	Occupied    int                     `json:"occupied"`
	Clusters    []stationClusterSummary `json:"clusters"`
	GeneratedAt string                  `json:"generatedAt"`
}

// handleStationSummary answers GET /api/v1/station/summary: the counts of the site nodes in all and by cluster.
func (g *Gateway) handleStationSummary(c *gin.Context) {
	items, _, ok := g.stationRecords(c)
	if !ok {
		return
	}
	summary := stationSummary{Total: len(items), ByPhase: map[string]int{"Bound": 0, "Offline": 0, "Conflict": 0, "Retired": 0, "Unknown": 0},
		Clusters: []stationClusterSummary{}, GeneratedAt: time.Now().UTC().Format(time.RFC3339)}
	byCluster := map[string]*stationClusterSummary{}
	for i := range items {
		item := &items[i]
		clusterID := item.Spec.ClusterID
		cluster := byCluster[clusterID]
		if cluster == nil {
			cluster = &stationClusterSummary{ClusterID: clusterID, Namespace: item.Namespace}
			byCluster[clusterID] = cluster
		}
		cluster.add(item)
		summary.ByPhase[stationPhase(item)]++
	}
	for _, cluster := range byCluster {
		summary.Robots += cluster.Robots
		summary.Alerts += cluster.Alerts
		summary.DriverReady += cluster.DriverReady
		summary.CameraFault += cluster.CameraFault
		summary.Occupied += cluster.Occupied
		summary.Clusters = append(summary.Clusters, *cluster)
	}
	summary.OtherNodes = summary.Total - summary.Robots
	sort.Slice(summary.Clusters, func(i, j int) bool { return summary.Clusters[i].ClusterID < summary.Clusters[j].ClusterID })
	c.JSON(http.StatusOK, summary)
}

// handleGetStation answers GET /api/v1/station/stations/:name?cluster_id=: one site node, without its network
// document.
func (g *Gateway) handleGetStation(c *gin.Context) {
	_, namespace, ok := g.clusterNamespace(c)
	if !ok {
		return
	}
	record, err := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace).Get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "site node not found")
		return
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Station API request failed")
		return
	}
	unstructured.RemoveNestedField(record.Object, "status", "config")
	c.JSON(http.StatusOK, record.Object)
}
