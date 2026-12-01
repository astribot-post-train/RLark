package db

import (
	"context"
	"time"

	"github.com/uptrace/bun"

	"github.com/rlinf/rlark/apps/rlark/pkg/network/observability"
)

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
	_, err := d.NewInsert().Model(&windows).On("CONFLICT DO NOTHING").Exec(ctx)
	return err
}

func (d *DB) DeleteExpiredNetworkWindows(ctx context.Context, cutoff time.Time) error {
	_, err := d.NewDelete().Model((*NetworkWindow)(nil)).Where("window_end < ?", cutoff).Exec(ctx)
	return err
}
