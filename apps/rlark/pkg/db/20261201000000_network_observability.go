package db

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// A migration is recorded as applied by a statement of its own after it commits, so one whose record failed runs again:
// our migrations use IF [NOT] EXISTS.
func init() {
	Migrations.MustRegister(func(ctx context.Context, database *bun.DB) error {
		return database.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.NewCreateTable().Model((*NetworkWindow)(nil)).IfNotExists().Exec(ctx); err != nil {
				return fmt.Errorf("create network telemetry table: %w", err)
			}
			_, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS network_windows_by_window_end ON network_windows (window_end)")
			return err
		})
	}, func(ctx context.Context, database *bun.DB) error {
		_, err := database.NewDropTable().Model((*NetworkWindow)(nil)).IfExists().Exec(ctx)
		return err
	})
}
