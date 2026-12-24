// Package pathhealth tells the state of the network paths between the nodes from the windows they report: each path's
// traffic, its probes and what they say of it, and the trend of both.
package pathhealth

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

// Inventory is the clusters and nodes there are, and the paths between the nodes; its JSON is stored with a snapshot.
type Inventory struct {
	Clusters []ClusterRef `json:"clusters"`
	Nodes    []Node       `json:"nodes"`
	Paths    []Path       `json:"paths,omitempty"`
}

// InventoryOf is the clusters in use and their nodes, without paths.
func InventoryOf(clusters []rlarkv1alpha1.Cluster, nodes []rlarkv1alpha1.Node) Inventory {
	inventory := Inventory{Clusters: []ClusterRef{}, Nodes: []Node{}}
	owners := make(map[string]string, len(clusters))
	for _, cluster := range clusters {
		if !cluster.DeletionTimestamp.IsZero() || cluster.Spec.Delisted {
			continue
		}
		owners[cluster.Spec.AgentNamespace] = cluster.Name
		inventory.Clusters = append(inventory.Clusters, ClusterRef{ID: cluster.Name, Name: cmp.Or(cluster.Spec.DisplayName, cluster.Name)})
	}
	for _, node := range nodes {
		cluster, exists := owners[node.Namespace]
		if !exists || !node.DeletionTimestamp.IsZero() || node.UID == "" {
			continue
		}
		entry := Node{NodeRef: observability.NodeRef{ClusterID: cluster, Name: node.Name, UID: string(node.UID)}}
		connected := apimeta.FindStatusCondition(node.Status.Conditions, rlarkv1alpha1.ConditionTypeAgentConnected)
		if connected != nil && connected.Status != metav1.ConditionUnknown {
			entry.Online = ptr.To(connected.Status == metav1.ConditionTrue)
		}
		inventory.Nodes = append(inventory.Nodes, entry)
	}
	sort.Slice(inventory.Clusters, func(i, j int) bool { return inventory.Clusters[i].ID < inventory.Clusters[j].ID })
	sort.Slice(inventory.Nodes, func(i, j int) bool { return inventory.Nodes[i].UID < inventory.Nodes[j].UID })
	return inventory
}

// TakeSnapshot stores the inventory as it is now, for the scope (one node, one cluster or all), and gives it the paths
// the windows of the scope show: they are read as of the stored snapshot's time.
func TakeSnapshot(ctx context.Context, database *db.DB, inventory *Inventory, clusterID, nodeUID string) (db.NetworkSnapshot, error) {
	snapshot := db.NetworkSnapshot{ID: uuid.NewString(), CapturedAt: time.Now().UTC(), ClusterID: clusterID, NodeUID: nodeUID}
	snapshot.Inventory, _ = json.Marshal(inventory)
	if err := database.CreateNetworkSnapshot(ctx, &snapshot); err != nil {
		return snapshot, err
	}
	rows, err := database.ReadNetworkWindows(ctx, snapshot, nil, observability.Retention)
	if err != nil {
		return snapshot, err
	}
	inventory.Paths = Paths(rows, *inventory, snapshot.CapturedAt)
	Sort(inventory.Paths, "state", false)
	snapshot.Inventory, _ = json.Marshal(inventory)
	return snapshot, database.SetNetworkSnapshotInventory(ctx, snapshot)
}

type ClusterRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Node struct {
	observability.NodeRef
	Online *bool `json:"online"`
}

type Health struct {
	SourceOnline      *bool   `json:"sourceOnline"`
	DestinationOnline *bool   `json:"destinationOnline"`
	ProbeState        string  `json:"probeState"`
	Reason            *string `json:"reason"`
}

type SampleWindow struct {
	WindowStart   time.Time `json:"windowStart"`
	WindowEnd     time.Time `json:"windowEnd"`
	LastUpdatedAt time.Time `json:"lastUpdatedAt"`
	State         string    `json:"state"`
}

type BusinessSample struct {
	SampleWindow
	UpBPS   int64 `json:"upBps"`
	DownBPS int64 `json:"downBps"`
}

type ProbeSample struct {
	SampleWindow
	Settled      int      `json:"settledCount"`
	Timeout      int      `json:"timeoutCount"`
	Disconnected int      `json:"disconnectCount"`
	Success      int      `json:"successCount"`
	P50          *float64 `json:"rttP50Ms"`
	P95          *float64 `json:"rttP95Ms"`
	ConnectP50   *float64 `json:"connectP50Ms"`
	ConnectP95   *float64 `json:"connectP95Ms"`
}

type Path struct {
	PathID           string                  `json:"pathId"`
	Source           observability.NodeRef   `json:"source"`
	Destination      observability.NodeRef   `json:"destination"`
	Transport        observability.Transport `json:"transport"`
	ProbeConfigured  bool                    `json:"probeConfigured"`
	BusinessExpected bool                    `json:"businessExpected"`
	Health           Health                  `json:"health"`
	Business         *BusinessSample         `json:"business"`
	Probe            *ProbeSample            `json:"probe"`
}

// ProbeStates are the states of a path's probe, the worst first.
var ProbeStates = []string{"unreachable", "timeout", "degraded", "unknown", "unsupported", "queued", "insufficient_samples", "unconfigured", "healthy"}

func pathID(key db.NetworkPathKey) string {
	encoded, _ := json.Marshal(key)
	return base64.RawURLEncoding.EncodeToString(encoded)
}

// DecodePathID is the path a Path.PathID names.
func DecodePathID(id string) (db.NetworkPathKey, error) {
	var key db.NetworkPathKey
	if len(id) > 600 {
		return key, fmt.Errorf("invalid path ID")
	}
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err == nil {
		err = json.Unmarshal(raw, &key)
	}
	named := key.SourceUID != "" && key.DestinationUID != "" && key.RouteID != ""
	known := key.Transport == observability.DirectTCP || key.Transport == observability.SSHRelay
	if err != nil || !named || !known || pathID(key) != id {
		return db.NetworkPathKey{}, fmt.Errorf("invalid path ID")
	}
	return key, nil
}

// Paths is each path the windows show between two nodes of the inventory; those of a node that was replaced since are
// left out.
func Paths(rows []db.NetworkWindow, inventory Inventory, now time.Time) []Path {
	nodes := make(map[string]Node, len(inventory.Nodes))
	for _, node := range inventory.Nodes {
		nodes[node.UID] = node
	}
	groups := make(map[db.NetworkPathKey][]db.NetworkWindow)
	for _, row := range rows {
		source, sourceCurrent := nodes[row.SourceUID]
		destination, destinationCurrent := nodes[row.DestinationUID]
		if !sourceCurrent || !destinationCurrent || source.NodeRef != row.Source || destination.NodeRef != row.Window.Destination {
			continue
		}
		key := db.NetworkPathKey{SourceUID: row.SourceUID, DestinationUID: row.DestinationUID, Transport: row.Transport, RouteID: row.RouteID}
		groups[key] = append(groups[key], row)
	}
	paths := make([]Path, 0, len(groups))
	for key, windows := range groups {
		path := pathOf(windows, now)
		path.PathID, path.Transport = pathID(key), key.Transport
		from, to := nodes[key.SourceUID], nodes[key.DestinationUID]
		path.Source, path.Health.SourceOnline = from.NodeRef, from.Online
		path.Destination, path.Health.DestinationOnline = to.NodeRef, to.Online
		paths = append(paths, path)
	}
	return paths
}

// pathOf is what the windows of one path, the latest last, show of it.
func pathOf(windows []db.NetworkWindow, now time.Time) Path {
	last := windows[len(windows)-1].Window
	path := Path{
		ProbeConfigured:  last.ProbeConfigured || last.Probe != nil,
		BusinessExpected: last.BusinessConfigured || last.Business != nil,
		Health:           Health{ProbeState: "unconfigured"},
	}
	if path.ProbeConfigured {
		path.Probe, path.Health.ProbeState, path.Health.Reason = probeSample(windows, now, probeWindow)
	}
	if path.BusinessExpected {
		path.Business = latestBusiness(windows, now)
	}
	return path
}

// sortValue is what the path is sorted by, false for a path without it: that one goes last.
func sortValue(path Path, key string) (float64, bool) {
	switch key {
	case "state":
		return float64(slices.Index(ProbeStates, path.Health.ProbeState)), true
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

// Sort orders the paths by state (the worst first), upBps, timeoutRate, noReplyRate, rttP95Ms or updatedAt.
func Sort(paths []Path, key string, desc bool) {
	sort.Slice(paths, func(i, j int) bool {
		a, b := paths[i], paths[j]
		av, aok := sortValue(a, key)
		bv, bok := sortValue(b, key)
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
