package db

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, database *bun.DB) error {
		return database.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE network_windows ADD COLUMN IF NOT EXISTS write_xid xid8 NOT NULL DEFAULT pg_current_xact_id()"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS network_snapshots (
				id uuid PRIMARY KEY, captured_at timestamptz NOT NULL, visibility pg_snapshot NOT NULL DEFAULT pg_current_snapshot(),
				cluster_id text NOT NULL, node_uid text NOT NULL, inventory jsonb NOT NULL
			)`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS network_windows_by_path_end ON network_windows (source_uid, destination_uid, transport, route_id, window_end)"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS network_snapshots_by_capture ON network_snapshots (captured_at)")
			return err
		})
	}, func(ctx context.Context, database *bun.DB) error {
		return database.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS network_snapshots"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS network_windows_by_path_end"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "ALTER TABLE network_windows DROP COLUMN IF EXISTS write_xid")
			return err
		})
	})
}
