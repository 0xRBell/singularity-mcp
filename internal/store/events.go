package store

import (
	"context"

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
