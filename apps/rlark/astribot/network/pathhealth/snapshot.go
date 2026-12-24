package pathhealth

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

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
