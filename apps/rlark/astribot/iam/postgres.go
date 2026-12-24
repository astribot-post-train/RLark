package iam

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"
)

type PostgresStore struct{ db *bun.DB }

func NewPostgresStore(db *bun.DB) *PostgresStore { return &PostgresStore{db: db} }

func rollbackIAMTransaction(tx bun.Tx, result *error) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		*result = errors.Join(*result, fmt.Errorf("roll back IAM transaction: %w", err))
	}
}

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

// userColumns are the columns of astribot_iam_users u, in the order of User.fields.
const userColumns = `u.id,u.username,u.display_name,u.role,u.disabled,u.password_hash,u.created_at,u.updated_at,u.last_login_at`

func (u *User) fields() []any {
	return []any{&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.Disabled, &u.PasswordHash, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt}
}

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	err := row.Scan(u.fields()...)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

// scanAll reads every row of a query; no rows are an empty list, never nil.
func scanAll[T any](rows *sql.Rows, err error, scan func(*sql.Rows) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []T{}
	for rows.Next() {
		one, err := scan(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, one)
	}
	return all, rows.Err()
}

// updatedOne is the outcome of a statement about one row, which must exist.
func updatedOne(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) GetUserByName(ctx context.Context, username string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM astribot_iam_users u WHERE u.username=?`, username))
}

func (s *PostgresStore) GetUser(ctx context.Context, id string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM astribot_iam_users u WHERE u.id=?`, id))
}

func (s *PostgresStore) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+` FROM astribot_iam_users u ORDER BY u.username`)
	return scanAll(rows, err, func(row *sql.Rows) (User, error) { return scanUser(row) })
}

func (s *PostgresStore) CreateUser(ctx context.Context, u User) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO astribot_iam_users(
			id,username,display_name,role,disabled,password_hash,created_at,updated_at)
		VALUES(?,?,?,?,?,?,now(),now())`,
		u.ID, u.Username, u.DisplayName, u.Role, u.Disabled, u.PasswordHash)
	const uniqueViolation = "23505"
	var refused pgdriver.Error
	if errors.As(err, &refused) && refused.Field('C') == uniqueViolation {
		return ErrConflict
	}
	return err
}

func (s *PostgresStore) UpdateUser(ctx context.Context, u User) (result error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer rollbackIAMTransaction(tx, &result)
	if err := updatedOne(tx.ExecContext(ctx, `UPDATE astribot_iam_users
		SET display_name=?,role=?,disabled=?,updated_at=now() WHERE id=?`,
		u.DisplayName, u.Role, u.Disabled, u.ID)); err != nil {
		return err
	}
	if u.Disabled {
		if _, err = tx.ExecContext(ctx, `DELETE FROM astribot_iam_sessions WHERE user_id=?`, u.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *PostgresStore) DeleteUser(ctx context.Context, id string) error {
	return updatedOne(s.db.ExecContext(ctx, `DELETE FROM astribot_iam_users WHERE id=?`, id))
}

func (s *PostgresStore) SetPassword(ctx context.Context, id, hash string) (result error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer rollbackIAMTransaction(tx, &result)
	if err := updatedOne(tx.ExecContext(ctx, `UPDATE astribot_iam_users
		SET password_hash=?,updated_at=now() WHERE id=?`, hash, id)); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM astribot_iam_sessions WHERE user_id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) TouchLogin(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE astribot_iam_users SET last_login_at=?,updated_at=? WHERE id=?`, at, at, id)
	return err
}

func (s *PostgresStore) CreateSession(ctx context.Context, v Session) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO astribot_iam_sessions(
			id,user_id,created_at,expires_at,last_seen_at,user_agent,ip)
		VALUES(?,?,?,?,?,?,?)`,
		v.ID, v.UserID, v.CreatedAt, v.ExpiresAt, v.LastSeenAt, v.UserAgent, v.IP)
	return err
}

func (s *PostgresStore) GetSession(ctx context.Context, id string, now time.Time) (Session, User, error) {
	var session Session
	var u User
	fields := append([]any{&session.ID, &session.UserID, &session.CreatedAt, &session.ExpiresAt}, u.fields()...)
	err := s.db.QueryRowContext(ctx, `SELECT s.id,s.user_id,s.created_at,s.expires_at,`+userColumns+`
		FROM astribot_iam_sessions s JOIN astribot_iam_users u ON u.id=s.user_id
		WHERE s.id=? AND s.expires_at>?`, id, now).Scan(fields...)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, User{}, ErrNotFound
	}
	if err != nil {
		return Session{}, User{}, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE astribot_iam_sessions SET last_seen_at=? WHERE id=?`, now, id); err != nil {
		return Session{}, User{}, err
	}
	return session, u, nil
}

func (s *PostgresStore) DeleteSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM astribot_iam_sessions WHERE id=?`, id)
	return err
}

func (s *PostgresStore) ListSessions(ctx context.Context, userID, currentID string) ([]SessionView, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,created_at,last_seen_at,expires_at,user_agent,ip
		FROM astribot_iam_sessions WHERE user_id=? ORDER BY created_at DESC`, userID)
	return scanAll(rows, err, func(row *sql.Rows) (v SessionView, err error) {
		err = row.Scan(&v.ID, &v.CreatedAt, &v.LastSeenAt, &v.ExpiresAt, &v.UserAgent, &v.IP)
		v.Current = v.ID == currentID
		return v, err
	})
}

func (s *PostgresStore) DeleteOtherSessions(ctx context.Context, userID, currentID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM astribot_iam_sessions WHERE user_id=? AND id<>?`, userID, currentID)
	return err
}

func (s *PostgresStore) DeleteExpiredSessions(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM astribot_iam_sessions WHERE expires_at<=?`, now)
	return err
}

func (s *PostgresStore) InsertAudit(ctx context.Context, e AuditEvent) error {
	detail, err := json.Marshal(e.Detail)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO astribot_iam_audit(
			ts,actor,actor_id,action,target,result,ip,detail)
		VALUES(COALESCE(?,now()),?,NULLIF(?,''),?,?,?,?,?::jsonb)`,
		e.Time, e.Actor, e.ActorID, e.Action, e.Target, e.Result, e.IP, string(detail))
	return err
}

func (s *PostgresStore) ListAudit(ctx context.Context, actor, action, result string, limit int) ([]AuditEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,ts,actor,COALESCE(actor_id,''),action,target,result,ip,detail
		FROM astribot_iam_audit
		WHERE (?='' OR actor=?) AND (?='' OR action=?) AND (?='' OR result=?)
		ORDER BY ts DESC,id DESC LIMIT ?`,
		actor, actor, action, action, result, result, limit)
	return scanAll(rows, err, func(row *sql.Rows) (e AuditEvent, err error) {
		var detail []byte
		if err := row.Scan(&e.ID, &e.Time, &e.Actor, &e.ActorID, &e.Action, &e.Target, &e.Result, &e.IP, &detail); err != nil {
			return e, err
		}
		_ = json.Unmarshal(detail, &e.Detail)
		return e, nil
	})
}
