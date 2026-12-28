package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

func (s *Store) CreateRun(ctx context.Context, run domain.Run) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (
			id, session_id, prompt, status, output_text, stop_reason,
			error, tool_call_count, usage_json, started_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		run.ID,
		run.SessionID,
		run.Prompt,
		string(run.Status),
		run.OutputText,
		nullString(run.StopReason),
		nullString(run.Error),
		run.ToolCallCount,
		nullString(run.UsageJSON),
		formatTime(run.StartedAt),
		nullTime(run.CompletedAt),
	)
	return err
}

func (s *Store) GetRun(ctx context.Context, id string) (domain.Run, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, session_id, prompt, status, output_text, stop_reason,
		       error, tool_call_count, usage_json, started_at, completed_at
		FROM runs WHERE id = ?
	`, id)
	run, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Run{}, domain.WrapError(domain.ErrNotFound, "run "+id, err)
	}
	return run, err
}

func (s *Store) ListRunsBySession(ctx context.Context, sessionID string) ([]domain.Run, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, session_id, prompt, status, output_text, stop_reason,
		       error, tool_call_count, usage_json, started_at, completed_at
		FROM runs
		WHERE session_id = ?
		ORDER BY started_at ASC
	`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []domain.Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpdateRunStatus(ctx context.Context, id string, status domain.RunStatus) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE runs SET status = ? WHERE id = ?
	`, string(status), id)
	return err
}

// TransitionRunStatus atomically transitions a Run only if its current status matches expected.
// Returns true if the row was updated.
func (s *Store) TransitionRunStatus(ctx context.Context, id string, expected, next domain.RunStatus) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE runs SET status = ? WHERE id = ? AND status = ?
	`, string(next), id, string(expected))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) AppendRunOutput(ctx context.Context, id, chunk string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE runs SET output_text = output_text || ? WHERE id = ?
	`, chunk, id)
	return err
}

func (s *Store) IncrementToolCalls(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE runs SET tool_call_count = tool_call_count + 1 WHERE id = ?
	`, id)
	return err
}

func (s *Store) CompleteRun(ctx context.Context, id string, status domain.RunStatus, stopReason, errMsg, usageJSON string) error {
	now := formatTime(domain.NowUTC())
	_, err := s.db.ExecContext(ctx, `
		UPDATE runs
		SET status = ?, stop_reason = ?, error = ?, usage_json = COALESCE(NULLIF(?, ''), usage_json), completed_at = ?
		WHERE id = ?
	`, string(status), nullString(stopReason), nullString(errMsg), usageJSON, now, id)
	return err
}

func scanRun(sc scanner) (domain.Run, error) {
	var (
		r              domain.Run
		status         string
		stopReason     sql.NullString
		errMsg         sql.NullString
		usageJSON      sql.NullString
		startedAtStr   string
		completedAtStr sql.NullString
	)
	if err := sc.Scan(
		&r.ID,
		&r.SessionID,
		&r.Prompt,
		&status,
		&r.OutputText,
		&stopReason,
		&errMsg,
		&r.ToolCallCount,
		&usageJSON,
		&startedAtStr,
		&completedAtStr,
	); err != nil {
		return domain.Run{}, err
	}
	r.Status = domain.RunStatus(status)
	r.StopReason = stopReason.String
	r.Error = errMsg.String
	r.UsageJSON = usageJSON.String
	var err error
	if r.StartedAt, err = parseTime(startedAtStr); err != nil {
		return domain.Run{}, err
	}
	if completedAtStr.Valid && completedAtStr.String != "" {
		t, err := parseTime(completedAtStr.String)
		if err != nil {
			return domain.Run{}, err
		}
		r.CompletedAt = &t
	}
	return r, nil
}
