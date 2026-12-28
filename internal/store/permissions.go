package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

func (s *Store) CreatePermissionRequest(ctx context.Context, pr domain.PermissionRequest) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO permission_requests (
			id, run_id, session_id, tool_name, kind, details_json,
			status, selected_option_id, resolution_reason, created_at, resolved_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		pr.ID,
		pr.RunID,
		pr.SessionID,
		pr.ToolName,
		string(pr.Kind),
		pr.DetailsJSON,
		string(pr.Status),
		nullString(pr.SelectedOptionID),
		nullString(string(pr.ResolutionReason)),
		formatTime(pr.CreatedAt),
		nullTime(pr.ResolvedAt),
	)
	return err
}

func (s *Store) GetPermissionRequest(ctx context.Context, id string) (domain.PermissionRequest, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, run_id, session_id, tool_name, kind, details_json,
		       status, selected_option_id, resolution_reason, created_at, resolved_at
		FROM permission_requests WHERE id = ?
	`, id)
	pr, err := scanPermissionRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.PermissionRequest{}, domain.WrapError(domain.ErrNotFound, "permission request "+id, err)
	}
	return pr, err
}

func (s *Store) ListPendingPermissionsBySession(ctx context.Context, sessionID string) ([]domain.PermissionRequest, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, run_id, session_id, tool_name, kind, details_json,
		       status, selected_option_id, resolution_reason, created_at, resolved_at
		FROM permission_requests
		WHERE session_id = ? AND status = ?
		ORDER BY created_at ASC
	`, sessionID, string(domain.PermPending))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []domain.PermissionRequest{}
	for rows.Next() {
		pr, err := scanPermissionRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, rows.Err()
}

func (s *Store) GetPendingPermissionByRun(ctx context.Context, runID string) (*domain.PermissionRequest, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, run_id, session_id, tool_name, kind, details_json,
		       status, selected_option_id, resolution_reason, created_at, resolved_at
		FROM permission_requests
		WHERE run_id = ? AND status = ?
		ORDER BY created_at DESC LIMIT 1
	`, runID, string(domain.PermPending))
	pr, err := scanPermissionRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pr, nil
}

// ResolvePermissionRequest atomically transitions a pending Permission Request to approved/denied.
// Returns domain.ErrAlreadyResolved if it was already resolved.
func (s *Store) ResolvePermissionRequest(ctx context.Context, id string, status domain.PermissionStatus, optionID string, reason domain.PermissionResolutionReason) (domain.PermissionRequest, error) {
	now := formatTime(domain.NowUTC())
	res, err := s.db.ExecContext(ctx, `
		UPDATE permission_requests
		SET status = ?, selected_option_id = ?, resolution_reason = ?, resolved_at = ?
		WHERE id = ? AND status = ?
	`, string(status), nullString(optionID), string(reason), now, id, string(domain.PermPending))
	if err != nil {
		return domain.PermissionRequest{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return domain.PermissionRequest{}, err
	}
	pr, err := s.GetPermissionRequest(ctx, id)
	if err != nil {
		return domain.PermissionRequest{}, err
	}
	if affected == 0 {
		return pr, domain.WrapError(domain.ErrAlreadyResolved, "permission request "+id, nil)
	}
	return pr, nil
}

func scanPermissionRequest(sc scanner) (domain.PermissionRequest, error) {
	var (
		pr               domain.PermissionRequest
		kind             string
		status           string
		selectedOptionID sql.NullString
		resolutionReason sql.NullString
		createdAtStr     string
		resolvedAtStr    sql.NullString
	)
	if err := sc.Scan(
		&pr.ID,
		&pr.RunID,
		&pr.SessionID,
		&pr.ToolName,
		&kind,
		&pr.DetailsJSON,
		&status,
		&selectedOptionID,
		&resolutionReason,
		&createdAtStr,
		&resolvedAtStr,
	); err != nil {
		return domain.PermissionRequest{}, err
	}
	pr.Kind = domain.PermissionKind(kind)
	pr.Status = domain.PermissionStatus(status)
	pr.SelectedOptionID = selectedOptionID.String
	pr.ResolutionReason = domain.PermissionResolutionReason(resolutionReason.String)
	var err error
	if pr.CreatedAt, err = parseTime(createdAtStr); err != nil {
		return domain.PermissionRequest{}, err
	}
	if resolvedAtStr.Valid && resolvedAtStr.String != "" {
		t, err := parseTime(resolvedAtStr.String)
		if err != nil {
			return domain.PermissionRequest{}, err
		}
		pr.ResolvedAt = &t
	}
	return pr, nil
}
