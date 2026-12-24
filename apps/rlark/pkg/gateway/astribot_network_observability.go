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
	"github.com/rlinf/rlark/apps/rlark/astribot/network/pathhealth"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type networkOverviewResponse struct {
	Version           string                  `json:"version"`
	SnapshotID        string                  `json:"snapshotId"`
	ServerTime        time.Time               `json:"serverTime"`
	Clusters          []pathhealth.ClusterRef `json:"clusters"`
	Nodes             []pathhealth.Node       `json:"nodes"`
	Paths             []pathhealth.Path       `json:"paths"`
	Coverage          pathhealth.Coverage     `json:"coverage"`
	TopologyTruncated bool                    `json:"topologyTruncated"`
}

func (g *Gateway) networkInventory(c *gin.Context) (pathhealth.Inventory, error) {
	inventory := pathhealth.Inventory{Clusters: []pathhealth.ClusterRef{}, Nodes: []pathhealth.Node{}}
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
		shown := pathhealth.ClusterRef{ID: cluster.Name, Name: cmp.Or(cluster.Spec.DisplayName, cluster.Name)}
		inventory.Clusters = append(inventory.Clusters, shown)
	}
	for _, node := range nodeRows {
		cluster, exists := owners[node.Namespace]
		if !exists || !node.DeletionTimestamp.IsZero() || node.UID == "" {
			continue
		}
		entry := pathhealth.Node{NodeRef: observability.NodeRef{ClusterID: cluster, Name: node.Name, UID: string(node.UID)}}
		connected := apimeta.FindStatusCondition(node.Status.Conditions, v1.ConditionTypeAgentConnected)
		if connected != nil && connected.Status != metav1.ConditionUnknown {
			entry.Online = ptr.To(connected.Status == metav1.ConditionTrue)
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

// boundNetworkQueries bounds what a network request reads from the management API and the database.
func boundNetworkQueries(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	c.Next()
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
	inventory, err := g.networkInventory(c)
	if err != nil {
		networkUnavailable(c, err)
		return
	}
	snapshot := db.NetworkSnapshot{ID: uuid.NewString(), CapturedAt: time.Now().UTC(), ClusterID: cluster, NodeUID: node}
	if err := g.storeNetworkSnapshot(c.Request.Context(), &snapshot, &inventory); err != nil {
		networkUnavailable(c, err)
		return
	}
	paths, coverage := inventory.Paths, pathhealth.CoverageOf(inventory, cluster, node)
	const maxTopologyEdges = 400
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, networkOverviewResponse{
		Version: observability.BatchVersion, SnapshotID: snapshot.ID, ServerTime: snapshot.CapturedAt,
		Clusters: inventory.Clusters, Nodes: inventory.Nodes, Coverage: coverage,
		Paths: paths[:min(maxTopologyEdges, len(paths))], TopologyTruncated: len(paths) > maxTopologyEdges,
	})
}

// storeNetworkSnapshot stores the snapshot, whose windows are then read as of its time, and gives the inventory the paths
// they show.
func (g *Gateway) storeNetworkSnapshot(ctx context.Context, snapshot *db.NetworkSnapshot, inventory *pathhealth.Inventory) error {
	snapshot.Inventory, _ = json.Marshal(inventory)
	if err := g.dbClient.CreateNetworkSnapshot(ctx, snapshot); err != nil {
		return err
	}
	rows, err := g.dbClient.ReadNetworkWindows(ctx, *snapshot, nil, observability.Retention)
	if err != nil {
		return err
	}
	inventory.Paths = pathhealth.Paths(rows, *inventory, snapshot.CapturedAt)
	pathhealth.Sort(inventory.Paths, "state", false)
	snapshot.Inventory, err = json.Marshal(inventory)
	if err != nil {
		return err
	}
	return g.dbClient.SetNetworkSnapshotInventory(ctx, *snapshot)
}

func (g *Gateway) readNetworkSnapshot(c *gin.Context) (db.NetworkSnapshot, pathhealth.Inventory, bool) {
	var inventory pathhealth.Inventory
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

func (q networkPathQuery) matches(path pathhealth.Path) bool {
	return (q.Transport == "" || q.Transport == string(path.Transport)) &&
		(q.State == "" || q.State == path.Health.ProbeState) &&
		(q.Source == "" || q.Source == path.Source.UID) &&
		(q.Destination == "" || q.Destination == path.Destination.UID)
}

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
	validState := q.State == "" || slices.Contains(pathhealth.ProbeStates, q.State)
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
	paths := []pathhealth.Path{}
	for _, path := range inventory.Paths {
		if query.matches(path) {
			paths = append(paths, path)
		}
	}
	// A newer snapshot can hold fewer paths than the one the cursor came from: that page is then empty.
	offset = min(offset, len(paths))
	pathhealth.Sort(paths, query.Sort, query.Order == "desc")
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

func (g *Gateway) getNetworkSamples(c *gin.Context) {
	key, err := pathhealth.DecodePathID(c.Param("id"))
	rawRange := c.DefaultQuery("rangeSeconds", "300")
	if err != nil || (rawRange != "300" && rawRange != "900") {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid network path or range")
		return
	}
	seconds, _ := strconv.Atoi(rawRange)
	history := time.Duration(seconds) * time.Second
	snapshot, inventory, ok := g.readNetworkSnapshot(c)
	if !ok {
		return
	}
	if !slices.ContainsFunc(inventory.Paths, func(path pathhealth.Path) bool { return path.PathID == c.Param("id") }) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "network path is not in the snapshot")
		return
	}
	rows, err := g.dbClient.ReadNetworkWindows(c.Request.Context(), snapshot, &key, history)
	if err != nil {
		networkUnavailable(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"snapshotId": snapshot.ID, "pathId": c.Param("id"), "points": pathhealth.Trend(rows, snapshot.CapturedAt, history),
	})
}
