package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/util/validation"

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
	clusters, err := g.registeredClusters(c.Request.Context())
	if err != nil {
		return pathhealth.Inventory{}, err
	}
	nodes, err := g.clusterNodes(c)
	if err != nil {
		return pathhealth.Inventory{}, err
	}
	if len(clusters) > 512 || len(nodes) > 2000 {
		return pathhealth.Inventory{}, errors.New("registered inventory exceeds network preview capacity")
	}
	return pathhealth.InventoryOf(clusters, nodes), nil
}

func networkUnavailable(c *gin.Context, err error) {
	log.FromContext(c.Request.Context()).Error(err, "Network observability query failed")
	respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "network observability is temporarily unavailable")
}

// boundNetworkQueries bounds what a network request reads from the management API and the database, which there has to be.
func (g *Gateway) boundNetworkQueries(c *gin.Context) {
	if g.dbClient == nil {
		respondError(c, http.StatusNotFound, CodeNotConfigured, "network observability is not configured")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	c.Next()
}

func (g *Gateway) getNetworkOverview(c *gin.Context) {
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
	snapshot.Inventory, _ = json.Marshal(inventory)
	return g.dbClient.SetNetworkSnapshotInventory(ctx, *snapshot)
}

func (g *Gateway) readNetworkSnapshot(c *gin.Context) (db.NetworkSnapshot, pathhealth.Inventory, bool) {
	var inventory pathhealth.Inventory
	id := c.Query("snapshotId")
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid snapshot ID")
		return db.NetworkSnapshot{}, inventory, false
	}
	snapshot, err := g.dbClient.ReadNetworkSnapshot(c.Request.Context(), id, time.Now())
	if err == nil {
		err = json.Unmarshal(snapshot.Inventory, &inventory)
	}
	if errors.Is(err, sql.ErrNoRows) {
		respondError(c, http.StatusConflict, CodeResourceConflict, "network observation snapshot expired")
		return snapshot, inventory, false
	}
	if err != nil {
		networkUnavailable(c, err)
		return snapshot, inventory, false
	}
	return snapshot, inventory, true
}

func (g *Gateway) getNetworkPaths(c *gin.Context) {
	limit, ok := queryLimit(c, 50, 200)
	if !ok {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid network path limit")
		return
	}
	query := pathhealth.Query{
		Transport: c.Query("transport"), State: c.Query("state"), Source: c.Query("source"), Destination: c.Query("destination"),
		Sort: c.DefaultQuery("sort", "state"), Order: c.DefaultQuery("order", "asc"), Limit: int(limit),
	}
	if err := query.Validate(); err != nil {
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
	offset, err := query.Offset(c.Query("cursor"))
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, err.Error())
		return
	}
	paths := query.Select(inventory.Paths)
	// A newer snapshot can hold fewer paths than the one the cursor came from: that page is then empty.
	shown, next := pageOf(offsetPage{offset: offset, limit: query.Limit}, paths)
	var nextCursor *string
	if next > 0 {
		nextCursor = new(query.Cursor(next))
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"snapshotId": snapshot.ID, "items": shown, "nextCursor": nextCursor, "total": len(paths)})
}

func (g *Gateway) getNetworkSamples(c *gin.Context) {
	key, err := pathhealth.DecodePathID(c.Param("id"))
	history := map[string]time.Duration{"300": 5 * time.Minute, "900": 15 * time.Minute}[c.DefaultQuery("rangeSeconds", "300")]
	if err != nil || history == 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "invalid network path or range")
		return
	}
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
