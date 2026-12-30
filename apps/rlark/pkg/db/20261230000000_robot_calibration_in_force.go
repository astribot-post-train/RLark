package db

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, database *bun.DB) error {
		return database.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			for _, statement := range []string{
				"ALTER TABLE robot_calibrations ADD COLUMN IF NOT EXISTS in_force boolean NOT NULL DEFAULT false",
				// Until now only the robots' Nodes said which round is in force: of a body whose Node is gone, the last that passed.
				`UPDATE robot_calibrations SET in_force = true WHERE id IN (
					SELECT DISTINCT ON (body_serial) id FROM robot_calibrations WHERE passed ORDER BY body_serial, finished_at DESC)`,
			} {
				if _, err := tx.ExecContext(ctx, statement); err != nil {
					return err
				}
			}
			return nil
		})
	}, func(ctx context.Context, database *bun.DB) error {
		_, err := database.ExecContext(ctx, "ALTER TABLE robot_calibrations DROP COLUMN IF EXISTS in_force")
		return err
	})
}
