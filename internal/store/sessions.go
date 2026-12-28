package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

func (s *Store) CreateSession(ctx context.Context, sess domain.Session) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (
			id, provider_id, acp_session_id, cwd, title, model, effort, mode,
			permission_policy, harness_name, status, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		sess.ID,
		sess.ProviderID,
		nullString(sess.ACPSessionID),
		sess.Cwd,
		sess.Title,
		nullString(sess.Model),
		nullString(sess.Effort),
		nullString(sess.Mode),
		string(sess.PermissionPolicy),
		nullString(sess.HarnessName),
		string(sess.Status),
		formatTime(sess.CreatedAt),
		formatTime(sess.UpdatedAt),
	)
	return err
}

func (s *Store) GetSession(ctx context.Context, id string) (domain.Session, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, provider_id, acp_session_id, cwd, title, model, effort, mode,
		       permission_policy, harness_name, status, checklist_json, created_at, updated_at
		FROM sessions WHERE id = ?
	`, id)
	sess, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Session{}, domain.WrapError(domain.ErrNotFound, "session "+id, err)
	}
	return sess, err
}

func (s *Store) ListSessions(ctx context.Context, filter domain.SessionFilter) ([]domain.Session, error) {
	var where []string
	var args []any

	if filter.ProviderID != "" {
		where = append(where, "provider_id = ?")
		args = append(args, filter.ProviderID)
	}
	if filter.Status != "" {
		where = append(where, "status = ?")
		args = append(args, string(filter.Status))
	}
	if filter.Cwd != "" {
		where = append(where, "cwd = ?")
		args = append(args, filter.Cwd)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	query := `
		SELECT id, provider_id, acp_session_id, cwd, title, model, effort, mode,
		       permission_policy, harness_name, status, checklist_json, created_at, updated_at
		FROM sessions
	`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY updated_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []domain.Session{}
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSessionStatus(ctx context.Context, id string, status domain.SessionStatus) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET status = ?, updated_at = ? WHERE id = ?
	`, string(status), formatTime(domain.NowUTC()), id)
	return err
}

func (s *Store) UpdateSessionACPID(ctx context.Context, id, acpSessionID string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET acp_session_id = ?, updated_at = ? WHERE id = ?
	`, nullString(acpSessionID), formatTime(domain.NowUTC()), id)
	return err
}

func (s *Store) UpdateSessionPolicy(ctx context.Context, id string, policy domain.PermissionPolicy) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET permission_policy = ?, updated_at = ? WHERE id = ?
	`, string(policy), formatTime(domain.NowUTC()), id)
	return err
}

func (s *Store) UpdateSessionModelEffort(ctx context.Context, id, model, effort string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET model = ?, effort = ?, updated_at = ? WHERE id = ?
	`, nullString(model), nullString(effort), formatTime(domain.NowUTC()), id)
	return err
}

func (s *Store) UpdateSessionChecklist(ctx context.Context, id string, checklist *domain.Checklist) error {
	var raw sql.NullString
	if checklist != nil && len(checklist.Items) > 0 {
		b, err := json.Marshal(checklist)
		if err != nil {
			return err
		}
		raw = sql.NullString{String: string(b), Valid: true}
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET checklist_json = ?, updated_at = ? WHERE id = ?
	`, raw, formatTime(domain.NowUTC()), id)
	return err
}

func (s *Store) FinalizeInFlightChecklists(ctx context.Context, now time.Time) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, checklist_json FROM sessions WHERE checklist_json IS NOT NULL
	`)
	if err != nil {
		return err
	}
	type pendingUpdate struct {
		id  string
		raw string
	}
	var updates []pendingUpdate
	for rows.Next() {
		var id string
		var raw sql.NullString
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		parsed := parseChecklistJSON(raw)
		if finalized, changed := domain.FinalizeChecklistInFlight(parsed, domain.ChecklistPending, now); changed {
			if b, err := json.Marshal(finalized); err == nil {
				updates = append(updates, pendingUpdate{id: id, raw: string(b)})
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, u := range updates {
		if _, err := s.db.ExecContext(ctx, `
			UPDATE sessions SET checklist_json = ?, updated_at = ? WHERE id = ?
		`, u.raw, formatTime(now), u.id); err != nil {
			return err
		}
	}
	return nil
}

func parseChecklistJSON(raw sql.NullString) *domain.Checklist {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return nil
	}
	var c domain.Checklist
	if err := json.Unmarshal([]byte(raw.String), &c); err != nil {
		return nil
	}
	if len(c.Items) == 0 {
		return nil
	}
	return &c
}

type scanner interface {
	Scan(dest ...any) error
}

func scanSession(sc scanner) (domain.Session, error) {
	var (
		sess          domain.Session
		acpID         sql.NullString
		model         sql.NullString
		effort        sql.NullString
		mode          sql.NullString
		policy        string
		harnessName   sql.NullString
		status        string
		checklistJSON sql.NullString
		createdAtStr  string
		updatedAtStr  string
	)
	if err := sc.Scan(
		&sess.ID,
		&sess.ProviderID,
		&acpID,
		&sess.Cwd,
		&sess.Title,
		&model,
		&effort,
		&mode,
		&policy,
		&harnessName,
		&status,
		&checklistJSON,
		&createdAtStr,
		&updatedAtStr,
	); err != nil {
		return domain.Session{}, err
	}
	sess.ACPSessionID = acpID.String
	sess.Model = model.String
	sess.Effort = effort.String
	sess.Mode = mode.String
	sess.PermissionPolicy = domain.PermissionPolicy(policy)
	sess.HarnessName = harnessName.String
	sess.Status = domain.SessionStatus(status)
	sess.Checklist = parseChecklistJSON(checklistJSON)
	var err error
	if sess.CreatedAt, err = parseTime(createdAtStr); err != nil {
		return domain.Session{}, err
	}
	if sess.UpdatedAt, err = parseTime(updatedAtStr); err != nil {
		return domain.Session{}, err
	}
	return sess, nil
}
