package iam

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/uptrace/bun"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// MigrateAndBootstrap brings the database to the current schema and gives an empty one its first accounts.
func (s *PostgresStore) MigrateAndBootstrap(ctx context.Context) (result error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin IAM migration transaction: %w", err)
	}
	defer rollbackIAMTransaction(tx, &result)
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(731942816)`); err != nil {
		return fmt.Errorf("lock IAM migrations: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS astribot_iam_schema_migrations (
		version BIGINT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("create IAM migration table: %w", err)
	}
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return fmt.Errorf("read IAM migrations: %w", err)
	}
	for _, entry := range entries {
		if err := applyMigration(ctx, tx, entry.Name()); err != nil {
			return err
		}
	}
	if err := bootstrapUsers(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit IAM migrations: %w", err)
	}
	return nil
}

// applyMigration applies the migration file (<version>_<name>.sql) unless the database already has its version.
func applyMigration(ctx context.Context, tx bun.Tx, file string) error {
	var version int64
	if _, err := fmt.Sscanf(file, "%d_", &version); err != nil {
		return fmt.Errorf("invalid migration filename %q", file)
	}
	var applied bool
	query := `SELECT EXISTS (SELECT 1 FROM astribot_iam_schema_migrations WHERE version=?)`
	if err := tx.QueryRowContext(ctx, query, version).Scan(&applied); err != nil {
		return fmt.Errorf("check IAM migration %d: %w", version, err)
	}
	if applied {
		return nil
	}
	statements, err := migrationFiles.ReadFile("migrations/" + file)
	if err != nil {
		return fmt.Errorf("read IAM migration %d: %w", version, err)
	}
	if _, err := tx.ExecContext(ctx, string(statements)); err != nil {
		return fmt.Errorf("apply IAM migration %d: %w", version, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO astribot_iam_schema_migrations(version) VALUES (?)`, version); err != nil {
		return fmt.Errorf("record IAM migration %d: %w", version, err)
	}
	return nil
}

// bootstrapUsers creates the first accounts of an installation that has none. Once any account exists the built-in
// ones are an administrator's to delete, and a restart must not bring them back with their documented passwords.
func bootstrapUsers(ctx context.Context, tx bun.Tx) error {
	var hasUsers bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM astribot_iam_users)`).Scan(&hasUsers); err != nil {
		return fmt.Errorf("check IAM users: %w", err)
	}
	if hasUsers {
		return nil
	}
	for _, account := range []struct {
		id, username, display string
		role                  Role
		password              string
	}{
		{"u_admin", "admin", "Administrator", RoleAdmin, "astribot"},
		{"u_user", "user", "Operator", RoleOperator, "123"},
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO astribot_iam_users(id,username,display_name,role,password_hash)
			VALUES(?,?,?,?,?)`,
			account.id, account.username, account.display, account.role, hashPassword(account.password)); err != nil {
			return fmt.Errorf("bootstrap IAM user %s: %w", account.username, err)
		}
	}
	return nil
}
