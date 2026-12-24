package gateway

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	v1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type networkCoverage struct {
	RegisteredNodes       int        `json:"registeredNodes"`
	ConfiguredProbes      int        `json:"configuredProbes"`
	FreshProbes           int        `json:"freshProbes"`
	ExpectedBusinessPaths int        `json:"expectedBusinessPaths"`
	FreshBusinessPaths    int        `json:"freshBusinessPaths"`
	Anomalies             int        `json:"anomalies"`
	ProbeUpdatedAt        *time.Time `json:"probeUpdatedAt"`
	BusinessUpdatedAt     *time.Time `json:"businessUpdatedAt"`
	BusinessRateBPS       *int64     `json:"businessRateBps"`
}

type networkOverviewResponse struct {
	Version           string               `json:"version"`
	SnapshotID        string               `json:"snapshotId"`
	ServerTime        time.Time            `json:"serverTime"`
	Clusters          []networkClusterRef  `json:"clusters"`
	Nodes             []networkNode        `json:"nodes"`
	Paths             []networkPathSummary `json:"paths"`
	Coverage          networkCoverage      `json:"coverage"`
	TopologyTruncated bool                 `json:"topologyTruncated"`
}

func (g *Gateway) networkInventory(c *gin.Context) (networkInventory, error) {
	inventory := networkInventory{Clusters: []networkClusterRef{}, Nodes: []networkNode{}}
	clusters, err := g.registeredClusters(c.Request.Context())
	if err != nil {
		return inventory, err
	}
	nodeRows, err := g.clusterNodes(c)
	if err != nil {
		return inventory, err
	}
	if len(clusters) > 512 || len(nodeRows) > 2000 {
		return inventory, fmt.Errorf("registered inventory exceeds network preview capacity")
	}
	owners := make(map[string]string, len(clusters))
	for _, cluster := range clusters {
		if !cluster.DeletionTimestamp.IsZero() || cluster.Spec.Delisted {
			continue
		}
		owners[cluster.Spec.AgentNamespace] = cluster.Name
		inventory.Clusters = append(inventory.Clusters, networkClusterRef{ID: cluster.Name, Name: cmp.Or(cluster.Spec.DisplayName, cluster.Name)})
	}
	for _, node := range nodeRows {
		cluster, exists := owners[node.Namespace]
		if !exists || !node.DeletionTimestamp.IsZero() || node.UID == "" {
			continue
		}
		entry := networkNode{NodeRef: observability.NodeRef{ClusterID: cluster, Name: node.Name, UID: string(node.UID)}}
		if connected := apimeta.FindStatusCondition(node.Status.Conditions, v1.ConditionTypeAgentConnected); connected != nil && connected.Status != metav1.ConditionUnknown {
			online := connected.Status == metav1.ConditionTrue
			entry.Online = &online
		}
		inventory.Nodes = append(inventory.Nodes, entry)
	}
	sort.Slice(inventory.Clusters, func(i, j int) bool { return inventory.Clusters[i].ID < inventory.Clusters[j].ID })
	sort.Slice(inventory.Nodes, func(i, j int) bool { return inventory.Nodes[i].UID < inventory.Nodes[j].UID })
	return inventory, nil
}

func networkUnavailable(c *gin.Context, err error) {
	log.FromContext(c.Request.Context()).Error(err, "Network observability query failed")
	respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "network observability is temporarily unavailable")
}

func (g *Gateway) getNetworkOverview(c *gin.Context) {
	if g.dbClient == nil {
		respondError(c, http.StatusNotFound, CodeNotConfigured, "network observability is not configured")
		return
	}
	cluster, node := c.Query("cluster"), c.Query("node")
	if (cluster != "" && len(validation.IsDNS1123Subdomain(cluster)) != 0) || len(node) > 64 {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid network scope")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	inventory, err := g.networkInventory(c)
	if err != nil {
		networkUnavailable(c, err)
		return
	}
	snapshot := db.NetworkSnapshot{ID: uuid.NewString(), CapturedAt: time.Now().UTC(), ClusterID: cluster, NodeUID: node}
	if err := g.storeNetworkSnapshot(ctx, &snapshot, &inventory); err != nil {
		networkUnavailable(c, err)
		return
	}
	paths, coverage := inventory.Paths, summarizeNetworkCoverage(inventory, snapshot)
	const maxTopologyEdges = 400
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, networkOverviewResponse{
		Version: observability.BatchVersion, SnapshotID: snapshot.ID, ServerTime: snapshot.CapturedAt,
		Clusters: inventory.Clusters, Nodes: inventory.Nodes, Paths: paths[:min(maxTopologyEdges, len(paths))], Coverage: coverage, TopologyTruncated: len(paths) > maxTopologyEdges,
	})
}

// storeNetworkSnapshot stores the snapshot, whose windows are then read as of its time, and gives the inventory the paths
// they show.
func (g *Gateway) storeNetworkSnapshot(ctx context.Context, snapshot *db.NetworkSnapshot, inventory *networkInventory) error {
	snapshot.Inventory, _ = json.Marshal(inventory)
	if err := g.dbClient.CreateNetworkSnapshot(ctx, snapshot); err != nil {
		return err
	}
	rows, err := g.dbClient.ReadNetworkWindows(ctx, *snapshot, nil, observability.Retention)
	if err != nil {
		return err
	}
	inventory.Paths = networkSummaries(rows, *inventory, snapshot.CapturedAt)
	sortNetworkPaths(inventory.Paths, "state", false)
	snapshot.Inventory, err = json.Marshal(inventory)
	if err != nil {
		return err
	}
	return g.dbClient.SetNetworkSnapshotInventory(ctx, *snapshot)
}

func summarizeNetworkCoverage(inventory networkInventory, snapshot db.NetworkSnapshot) networkCoverage {
	var coverage networkCoverage
	for _, node := range inventory.Nodes {
		inScope := snapshot.ClusterID == "" || node.ClusterID == snapshot.ClusterID
		if snapshot.NodeUID != "" {
			inScope = node.UID == snapshot.NodeUID
		}
		if inScope {
			coverage.RegisteredNodes++
		}
	}
	for _, path := range inventory.Paths {
		coverage.addProbe(path)
		coverage.addBusiness(path)
	}
	return coverage
}

func (coverage *networkCoverage) addProbe(path networkPathSummary) {
	if !path.ProbeConfigured {
		return
	}
	coverage.ConfiguredProbes++
	if path.Probe == nil || path.Probe.State != "fresh" {
		return
	}
	coverage.FreshProbes++
	coverage.ProbeUpdatedAt = laterTime(coverage.ProbeUpdatedAt, path.Probe.LastUpdatedAt)
	if slices.Contains([]string{"degraded", "timeout", "unreachable"}, path.Health.ProbeState) {
		coverage.Anomalies++
	}
}

func (coverage *networkCoverage) addBusiness(path networkPathSummary) {
	if !path.BusinessExpected {
		return
	}
	coverage.ExpectedBusinessPaths++
	if path.Business == nil || path.Business.State != "fresh" {
		return
	}
	coverage.FreshBusinessPaths++
	coverage.BusinessUpdatedAt = laterTime(coverage.BusinessUpdatedAt, path.Business.LastUpdatedAt)
	sum := ptr.Deref(coverage.BusinessRateBPS, 0) + path.Business.UpBPS + path.Business.DownBPS
	coverage.BusinessRateBPS = ptr.To(min(networkMaxRate, sum))
}

func laterTime(latest *time.Time, updated time.Time) *time.Time {
	if latest == nil || updated.After(*latest) {
		return &updated
	}
	return latest
}

func (g *Gateway) readNetworkSnapshot(c *gin.Context) (db.NetworkSnapshot, networkInventory, bool) {
	var inventory networkInventory
	if g.dbClient == nil {
		respondError(c, http.StatusNotFound, CodeNotConfigured, "network observability is not configured")
		return db.NetworkSnapshot{}, inventory, false
	}
	id := c.Query("snapshotId")
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid snapshot ID")
		return db.NetworkSnapshot{}, inventory, false
	}
	snapshot, err := g.dbClient.ReadNetworkSnapshot(c.Request.Context(), id, time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		respondError(c, http.StatusConflict, CodeResourceConflict, "network observation snapshot expired")
		return snapshot, inventory, false
	}
	if err != nil {
		networkUnavailable(c, err)
		return snapshot, inventory, false
	}
	if err := json.Unmarshal(snapshot.Inventory, &inventory); err != nil {
		networkUnavailable(c, err)
		return snapshot, inventory, false
	}
	return snapshot, inventory, true
}

type networkPathQuery struct {
	Transport   string
	State       string
	Source      string
	Destination string
	Sort        string
	Order       string
	Limit       int
}

func (q networkPathQuery) matches(path networkPathSummary) bool {
	return (q.Transport == "" || q.Transport == string(path.Transport)) &&
		(q.State == "" || q.State == path.Health.ProbeState) &&
		(q.Source == "" || q.Source == path.Source.UID) &&
		(q.Destination == "" || q.Destination == path.Destination.UID)
}

// networkProbeStates are the states of a path's probe, the worst first.
var networkProbeStates = []string{"unreachable", "timeout", "degraded", "unknown", "unsupported", "queued", "insufficient_samples", "unconfigured", "healthy"}

func parseNetworkPathQuery(c *gin.Context) (networkPathQuery, error) {
	q := networkPathQuery{
		Transport: c.Query("transport"), State: c.Query("state"), Source: c.Query("source"), Destination: c.Query("destination"),
		Sort: c.DefaultQuery("sort", "state"), Order: c.DefaultQuery("order", "asc"), Limit: 50,
	}
	if value := c.Query("limit"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 200 {
			return q, fmt.Errorf("invalid network path limit")
		}
		q.Limit = n
	}
	validTransport := slices.Contains([]string{"", string(observability.DirectTCP), string(observability.SSHRelay)}, q.Transport)
	validState := q.State == "" || slices.Contains(networkProbeStates, q.State)
	validOrder := slices.Contains([]string{"asc", "desc"}, q.Order) &&
		slices.Contains([]string{"state", "upBps", "timeoutRate", "noReplyRate", "rttP95Ms", "updatedAt"}, q.Sort)
	if !validTransport || !validState || !validOrder || len(q.Source) > 64 || len(q.Destination) > 64 {
		return q, fmt.Errorf("invalid network path filters")
	}
	return q, nil
}

type networkCursor struct {
	Scope  string
	Offset int
}

// networkCursorScope ties a cursor to its filters and sort, not to a snapshot: the console takes a new snapshot at
// every poll and stays on its page.
func networkCursorScope(q networkPathQuery) string {
	encoded, _ := json.Marshal(q)
	sum := sha256.Sum256(encoded)
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

func networkOffset(raw, scope string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	var cursor networkCursor
	if len(raw) > 128 {
		return 0, fmt.Errorf("invalid network cursor")
	}
	urlBytes, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(urlBytes, &cursor) != nil || cursor.Scope != scope || cursor.Offset <= 0 {
		return 0, fmt.Errorf("invalid network cursor")
	}
	return cursor.Offset, nil
}

func (g *Gateway) getNetworkPaths(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	query, err := parseNetworkPathQuery(c)
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, err.Error())
		return
	}
	snapshot, inventory, ok := g.readNetworkSnapshot(c)
	if !ok {
		return
	}
	if snapshot.ClusterID != c.Query("cluster") || snapshot.NodeUID != c.Query("node") {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "network path scope does not match the snapshot")
		return
	}
	scope := networkCursorScope(query)
	offset, err := networkOffset(c.Query("cursor"), scope)
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, err.Error())
		return
	}
	// Never nil: no paths are answered as an empty list.
	paths := []networkPathSummary{}
	for _, path := range inventory.Paths {
		if query.matches(path) {
			paths = append(paths, path)
		}
	}
	// A newer snapshot can hold fewer paths than the one the cursor came from: that page is then empty.
	offset = min(offset, len(paths))
	sortNetworkPaths(paths, query.Sort, query.Order == "desc")
	end := min(offset+query.Limit, len(paths))
	var next *string
	if end < len(paths) {
		b, _ := json.Marshal(networkCursor{Scope: scope, Offset: end})
		cursor := base64.RawURLEncoding.EncodeToString(b)
		next = &cursor
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"snapshotId": snapshot.ID, "items": paths[offset:end], "nextCursor": next, "total": len(paths)})
}

// networkPathSortValue is what the path is sorted by, false for a path without it: that one goes last.
func networkPathSortValue(path networkPathSummary, key string) (float64, bool) {
	switch key {
	case "state":
		return float64(slices.Index(networkProbeStates, path.Health.ProbeState)), true
	case "upBps":
		if path.Business != nil {
			return float64(path.Business.UpBPS), true
		}
	case "timeoutRate":
		if path.Probe != nil && path.Probe.Settled > 0 {
			return float64(path.Probe.Timeout) / float64(path.Probe.Settled), true
		}
	case "noReplyRate":
		if path.Probe != nil && path.Probe.Settled > 0 {
			return float64(path.Probe.Timeout+path.Probe.Disconnected) / float64(path.Probe.Settled), true
		}
	case "rttP95Ms":
		if path.Probe != nil && path.Probe.P95 != nil {
			return *path.Probe.P95, true
		}
	case "updatedAt":
		var updated time.Time
		if path.Business != nil {
			updated = path.Business.LastUpdatedAt
		}
		if path.Probe != nil && path.Probe.LastUpdatedAt.After(updated) {
			updated = path.Probe.LastUpdatedAt
		}
		if !updated.IsZero() {
			return float64(updated.UnixMicro()), true
		}
	}
	return 0, false
}

func sortNetworkPaths(paths []networkPathSummary, key string, desc bool) {
	sort.Slice(paths, func(i, j int) bool {
		a, b := paths[i], paths[j]
		av, aok := networkPathSortValue(a, key)
		bv, bok := networkPathSortValue(b, key)
		if aok != bok {
			return aok
		}
		if av == bv {
			return a.PathID < b.PathID
		}
		if desc {
			return av > bv
		}
		return av < bv
	})
}

func (g *Gateway) getNetworkSamples(c *gin.Context) {
	key, err := decodeNetworkPathID(c.Param("id"))
	rawRange := c.DefaultQuery("rangeSeconds", "300")
	if err != nil || (rawRange != "300" && rawRange != "900") {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid network path or range")
		return
	}
	seconds, _ := strconv.Atoi(rawRange)
	history := time.Duration(seconds) * time.Second
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	snapshot, inventory, ok := g.readNetworkSnapshot(c)
	if !ok {
		return
	}
	if !slices.ContainsFunc(inventory.Paths, func(path networkPathSummary) bool { return path.PathID == c.Param("id") }) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "network path is not in the snapshot")
		return
	}
	rows, err := g.dbClient.ReadNetworkWindows(ctx, snapshot, &key, history)
	if err != nil {
		networkUnavailable(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"snapshotId": snapshot.ID, "pathId": c.Param("id"), "points": networkTrend(rows, snapshot.CapturedAt, history),
	})
}
