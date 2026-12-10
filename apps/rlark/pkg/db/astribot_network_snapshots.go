package db

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
)

const NetworkSnapshotLifetime = 30 * time.Second

type NetworkSnapshot struct {
	bun.BaseModel `bun:"table:network_snapshots"`
	ID            string `bun:",pk,type:uuid"`
	CapturedAt    time.Time
	ClusterID     string
	NodeUID       string
	Inventory     json.RawMessage `bun:",type:jsonb"`
}

func (d *DB) CreateNetworkSnapshot(ctx context.Context, snapshot *NetworkSnapshot) error {
	_, err := d.NewInsert().Model(snapshot).Exec(ctx)
	return err
}

func (d *DB) ReadNetworkSnapshot(ctx context.Context, id string, now time.Time) (NetworkSnapshot, error) {
	var snapshot NetworkSnapshot
	err := d.NewSelect().Model(&snapshot).Where("id = ? AND captured_at >= ?", id, now.Add(-NetworkSnapshotLifetime)).Scan(ctx)
	return snapshot, err
}

// SetNetworkSnapshotInventory materializes the exact summary for later pages.
func (d *DB) SetNetworkSnapshotInventory(ctx context.Context, snapshot NetworkSnapshot) error {
	_, err := d.NewUpdate().Model(&snapshot).Column("inventory").WherePK().Exec(ctx)
	return err
}

type NetworkPathKey struct {
	SourceUID      string
	DestinationUID string
	Transport      observability.Transport
	RouteID        string
}

func (d *DB) ReadNetworkWindows(ctx context.Context, snapshot NetworkSnapshot, path *NetworkPathKey, history time.Duration) ([]NetworkWindow, error) {
	// The capture transaction's visibility excludes writes committed after the
	// snapshot, even when their event time predates its capture time.
	const limit = 40000
	windows := make([]NetworkWindow, 0)
	q := d.NewSelect().Model(&windows).ModelTableExpr("network_windows AS w").
		ColumnExpr("w.source_uid, w.destination_uid, w.transport, w.route_id, w.epoch, w.sequence, w.window_end, w.received_at, w.source, w.window_data").
		Join("JOIN network_snapshots AS s ON s.id = ?", snapshot.ID).
		Where("w.window_end > ? AND w.window_end <= ?", snapshot.CapturedAt.Add(-history), snapshot.CapturedAt).
		Where("pg_visible_in_snapshot(w.write_xid, s.visibility)").
		OrderExpr("w.window_end, w.received_at, w.source_uid, w.destination_uid, w.transport, w.route_id, w.epoch, w.sequence").
		Limit(limit + 1)
	if snapshot.NodeUID != "" {
		q.Where("(w.source_uid = ? OR w.destination_uid = ?)", snapshot.NodeUID, snapshot.NodeUID)
	}
	if snapshot.ClusterID != "" {
		q.Where("(w.source->>'clusterId' = ? OR w.window_data->'destination'->>'clusterId' = ?)", snapshot.ClusterID, snapshot.ClusterID)
	}
	if path != nil {
		q.Where("w.source_uid = ? AND w.destination_uid = ? AND w.transport = ? AND w.route_id = ?",
			path.SourceUID, path.DestinationUID, path.Transport, path.RouteID)
	}
	if err := q.Scan(ctx); err != nil {
		return nil, err
	}
	if len(windows) > limit {
		return nil, fmt.Errorf("network snapshot exceeds preview read budget")
	}
	return windows, nil
}

func (d *DB) DeleteExpiredNetworkSnapshots(ctx context.Context, now time.Time) error {
	_, err := d.NewDelete().Model((*NetworkSnapshot)(nil)).Where("captured_at < ?", now.Add(-2*NetworkSnapshotLifetime)).Exec(ctx)
	return err
}
