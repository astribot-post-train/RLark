package db

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, database *bun.DB) error {
		return database.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			for _, statement := range []string{
				`CREATE TABLE IF NOT EXISTS robot_calibrations (
					id uuid PRIMARY KEY, body_serial text NOT NULL, namespace text NOT NULL, node text NOT NULL, place text NOT NULL,
					holder text NOT NULL, episode text NOT NULL, code text NOT NULL, method text NOT NULL, created_by text NOT NULL,
					started_at timestamptz NOT NULL, finished_at timestamptz, passed boolean NOT NULL DEFAULT false, record jsonb
				)`,
				"CREATE INDEX IF NOT EXISTS robot_calibrations_by_body ON robot_calibrations (body_serial, started_at DESC)",
				`CREATE TABLE IF NOT EXISTS robot_calibration_poses (
					calibration_id uuid NOT NULL REFERENCES robot_calibrations (id) ON DELETE CASCADE, number integer NOT NULL,
					record jsonb NOT NULL, PRIMARY KEY (calibration_id, number)
				)`,
				`CREATE TABLE IF NOT EXISTS robot_calibration_pictures (
					calibration_id uuid NOT NULL, pose integer NOT NULL, name text NOT NULL, jpeg bytea NOT NULL,
					PRIMARY KEY (calibration_id, pose, name),
					FOREIGN KEY (calibration_id, pose) REFERENCES robot_calibration_poses (calibration_id, number) ON DELETE CASCADE
				)`,
			} {
				if _, err := tx.ExecContext(ctx, statement); err != nil {
					return err
				}
			}
			return nil
		})
	}, func(ctx context.Context, database *bun.DB) error {
		_, err := database.ExecContext(ctx, "DROP TABLE IF EXISTS robot_calibration_pictures, robot_calibration_poses, robot_calibrations")
		return err
	})
}
