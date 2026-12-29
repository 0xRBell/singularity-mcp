package store

import (
	"context"
	"encoding/json"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

func (s *Store) AppendRunEvent(ctx context.Context, ev domain.RunEvent) (domain.RunEvent, error) {
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = domain.NowUTC()
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO run_events (run_id, session_id, kind, payload_json, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, ev.RunID, ev.SessionID, string(ev.Kind), ev.PayloadJSON, formatTime(ev.CreatedAt))
	if err != nil {
		return domain.RunEvent{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return domain.RunEvent{}, err
	}
	ev.ID = id
	return ev, nil
}

// AppendRunTextChunk appends coalesced text to runs.output_text and inserts a text_chunk
// RunEvent inside a single SQLite transaction.
func (s *Store) AppendRunTextChunk(ctx context.Context, runID, sessionID, text string) (domain.RunEvent, error) {
	now := domain.NowUTC()
	raw, _ := json.Marshal(map[string]any{"text": text})
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.RunEvent{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		UPDATE runs SET output_text = output_text || ? WHERE id = ?
	`, text, runID); err != nil {
		return domain.RunEvent{}, err
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO run_events (run_id, session_id, kind, payload_json, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, runID, sessionID, string(domain.EventTextChunk), string(raw), formatTime(now))
	if err != nil {
		return domain.RunEvent{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return domain.RunEvent{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.RunEvent{}, err
	}
	return domain.RunEvent{
		ID:          id,
		RunID:       runID,
		SessionID:   sessionID,
		Kind:        domain.EventTextChunk,
		PayloadJSON: string(raw),
		CreatedAt:   now,
	}, nil
}

func (s *Store) ListRunEventsBySession(ctx context.Context, sessionID string) ([]domain.RunEvent, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, run_id, session_id, kind, payload_json, created_at
		FROM run_events
		WHERE session_id = ?
		ORDER BY id ASC
	`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []domain.RunEvent{}
	for rows.Next() {
		var (
			ev           domain.RunEvent
			kind         string
			createdAtStr string
		)
		if err := rows.Scan(&ev.ID, &ev.RunID, &ev.SessionID, &kind, &ev.PayloadJSON, &createdAtStr); err != nil {
			return nil, err
		}
		ev.Kind = domain.RunEventKind(kind)
		t, err := parseTime(createdAtStr)
		if err != nil {
			return nil, err
		}
		ev.CreatedAt = t
		out = append(out, ev)
	}
	return out, rows.Err()
}
