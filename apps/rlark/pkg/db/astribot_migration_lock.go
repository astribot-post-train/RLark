package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/uptrace/bun/driver/pgdriver"
)

func newConnector(cfg Config) *pgdriver.Connector {
	return pgdriver.NewConnector(
		pgdriver.WithDSN(cfg.DSN()),
		pgdriver.WithTimeout(5*time.Second),
		pgdriver.WithWriteTimeout(30*time.Second),
		pgdriver.WithReadTimeout(30*time.Second),
	)
}

// lockMigrations lets one process migrate at a time. Bun runs its migrations using the main pool: the advisory lock
// is on a transaction of its own connection, so installations with a one-connection pool can still migrate, and
// PostgreSQL releases it if the process exits.
func (d *DB) lockMigrations(ctx context.Context) (unlock func(), err error) {
	lockDB := sql.OpenDB(newConnector(d.cfg))
	lock, err := lockDB.BeginTx(ctx, nil)
	if err != nil {
		_ = lockDB.Close()
		return nil, fmt.Errorf("start migration lock transaction: %w", err)
	}
	unlock = func() {
		_ = lock.Rollback()
		_ = lockDB.Close()
	}
	if _, err := lock.ExecContext(ctx, "SELECT pg_advisory_xact_lock(1380733778, 1)"); err != nil {
		unlock()
		return nil, fmt.Errorf("lock PostgreSQL migrations: %w", err)
	}
	return unlock, nil
}
