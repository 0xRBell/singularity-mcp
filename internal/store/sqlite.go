package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

type Store struct {
	db *sql.DB
}

func Open(ctx context.Context, dbPath string) (*Store, error) {
	if dbPath != ":memory:" {
		dir := filepath.Dir(dbPath)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create db dir %s: %w", dir, err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	// SQLite handles concurrent readers well in WAL mode, and a single writer connection avoids SQLITE_BUSY races in-process.
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := db.ExecContext(ctx, p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("exec %s: %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate sqlite: %w", err)
	}
	if err := s.ReconcileOrphans(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("reconcile orphans: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

// ReconcileOrphans marks any active Runs and pending Permission Requests left over from a killed daemon as interrupted/denied.
func (s *Store) ReconcileOrphans(ctx context.Context) error {
	now := formatTime(domain.NowUTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		UPDATE runs
		SET status = ?, error = ?, completed_at = ?
		WHERE status IN (?, ?)
	`, string(domain.RunInterrupted), string(domain.ReasonDaemonRestarted), now, string(domain.RunRunning), string(domain.RunWaitingPermission)); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE permission_requests
		SET status = ?, resolution_reason = ?, resolved_at = ?
		WHERE status = ?
	`, string(domain.PermDenied), string(domain.ReasonDaemonRestarted), now, string(domain.PermPending)); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE sessions
		SET status = ?, updated_at = ?
		WHERE status IN (?, ?)
	`, string(domain.SessionError), now, string(domain.SessionRunning), string(domain.SessionWaitingPermission)); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	return s.FinalizeInFlightChecklists(ctx, domain.NowUTC())
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, s)
}

func nullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func nullTime(t *time.Time) sql.NullString {
	if t == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: formatTime(*t), Valid: true}
}
