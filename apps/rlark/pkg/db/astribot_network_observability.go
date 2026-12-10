package db

import (
	"context"
	"errors"
	"time"

	"github.com/uptrace/bun"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
)

const MaxNetworkWindowsPerSource = 4096

var ErrNetworkWindowQuota = errors.New("network telemetry source quota exceeded")

// NetworkWindow is an immutable observation. Its primary key makes retries
// harmless even if an Agent loses the response after a successful commit.
type NetworkWindow struct {
	bun.BaseModel  `bun:"table:network_windows"`
	SourceUID      string                  `bun:",pk"`
	DestinationUID string                  `bun:",pk"`
	Transport      observability.Transport `bun:",pk"`
	RouteID        string                  `bun:",pk"`
	Epoch          string                  `bun:",pk"`
	Sequence       int64                   `bun:",pk"`
	WindowEnd      time.Time               `bun:",notnull"`
	ReceivedAt     time.Time               `bun:",notnull"`
	Source         observability.NodeRef   `bun:"source,type:jsonb,notnull"`
	Window         observability.Window    `bun:"window_data,type:jsonb,notnull"`
}

func (d *DB) InsertNetworkBatch(ctx context.Context, batch observability.Batch, now time.Time) error {
	windows := make([]NetworkWindow, 0, len(batch.Windows))
	for _, window := range batch.Windows {
		windows = append(windows, NetworkWindow{
			SourceUID: batch.Source.UID, DestinationUID: window.Destination.UID,
			Transport: window.Transport, RouteID: window.RouteID, Epoch: batch.Epoch,
			Sequence: window.Sequence, WindowEnd: window.End, ReceivedAt: now, Source: batch.Source, Window: window,
		})
	}
	return d.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var locked bool
		if err := tx.NewRaw("SELECT pg_try_advisory_xact_lock(1380733779, hashtext(?))", batch.Source.UID).Scan(ctx, &locked); err != nil {
			return err
		}
		if !locked {
			return ErrNetworkWindowQuota
		}
		result, err := tx.NewInsert().Model(&windows).On("CONFLICT DO NOTHING").Exec(ctx)
		if err != nil {
			return err
		}
		added, err := result.RowsAffected()
		if err != nil || added == 0 {
			return err
		}
		count, err := tx.NewSelect().Model((*NetworkWindow)(nil)).Where("source_uid = ?", batch.Source.UID).Count(ctx)
		if err != nil {
			return err
		}
		if count > MaxNetworkWindowsPerSource {
			return ErrNetworkWindowQuota
		}
		return nil
	})
}

func (d *DB) DeleteExpiredNetworkWindows(ctx context.Context, cutoff time.Time) error {
	const limit = 5000
	for {
		result, err := d.ExecContext(ctx, `DELETE FROM network_windows WHERE ctid IN (
			SELECT ctid FROM network_windows WHERE window_end < ? ORDER BY window_end LIMIT ? FOR UPDATE SKIP LOCKED
		)`, cutoff, limit)
		if err != nil {
			return err
		}
		removed, err := result.RowsAffected()
		if err != nil || removed < limit {
			return err
		}
	}
}
