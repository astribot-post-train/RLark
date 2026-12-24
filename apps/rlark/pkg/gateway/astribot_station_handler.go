package gateway

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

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

// stationRecords is every record of the request's scope with its Node's metadata, and the clusters' names by
// namespace. On failure it has answered.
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
	records, err := g.enrollmentsWithNodes(c.Request.Context(), scope)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Station API request failed")
		return nil, nil, false
	}
	return records, names, true
}

// enrollmentsWithNodes is every record of the scope, merged with the RLark Node of its namespace and name.
func (g *Gateway) enrollmentsWithNodes(ctx context.Context, scope dynamic.ResourceInterface) ([]stationv1alpha1.NetworkEnrollment, error) {
	raw, err := listAllPages(ctx, scope)
	if err != nil {
		return nil, err
	}
	records, err := listFromUnstructured[stationv1alpha1.NetworkEnrollment](raw)
	if err != nil {
		return nil, err
	}
	nodesOf := map[string]map[string]*rlarkv1alpha1.Node{}
	for i := range records {
		record := &records[i]
		nodes, read := nodesOf[record.Namespace]
		if !read {
			if nodes, err = g.nodesByName(ctx, record.Namespace); err != nil {
				return nil, err
			}
			nodesOf[record.Namespace] = nodes
		}
		if node := nodes[record.Name]; node != nil {
			stations.MergeNode(record, node)
		}
	}
	return records, nil
}

func (g *Gateway) nodesByName(ctx context.Context, namespace string) (map[string]*rlarkv1alpha1.Node, error) {
	raw, err := listAllPages(ctx, g.stationClient.Resource(siteNodeGVR).Namespace(namespace))
	if err != nil {
		return nil, err
	}
	nodes, err := listFromUnstructured[rlarkv1alpha1.Node](raw)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]*rlarkv1alpha1.Node, len(nodes))
	for i := range nodes {
		byName[nodes[i].Name] = &nodes[i]
	}
	return byName, nil
}

func (g *Gateway) handleFilteredStations(c *gin.Context) {
	filter, err := stations.ParseEnrollmentFilter(c.Query)
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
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
	records, clusterNames, ok := g.stationRecords(c)
	if !ok {
		return
	}
	matched := slices.DeleteFunc(records, func(record stationv1alpha1.NetworkEnrollment) bool {
		return !filter.Matches(&record, clusterNames[record.Namespace])
	})
	filter.Sort(matched, clusterNames)
	start := min(offset, len(matched))
	end := min(start+int(options.Limit), len(matched))
	page, next := matched[start:end], ""
	if end < len(matched) {
		next = strconv.Itoa(end)
	}
	for i := range page {
		page[i].Status.Config = ""
	}
	c.JSON(http.StatusOK, gin.H{"items": page, "continue": next, "totalMatched": len(matched)})
}

// handleStationSummary answers GET /api/v1/station/summary: the counts of the site nodes in all and by cluster.
func (g *Gateway) handleStationSummary(c *gin.Context) {
	records, _, ok := g.stationRecords(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, stations.SummarizeEnrollments(records, time.Now()))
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
