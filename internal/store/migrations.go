package store

import "context"

const schemaSQL = `
CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	provider_id TEXT NOT NULL,
	acp_session_id TEXT,
	cwd TEXT NOT NULL,
	title TEXT NOT NULL,
	model TEXT,
	effort TEXT,
	mode TEXT,
	permission_policy TEXT NOT NULL,
	harness_name TEXT,
	status TEXT NOT NULL,
	checklist_json TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS runs (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	prompt TEXT NOT NULL,
	status TEXT NOT NULL,
	output_text TEXT NOT NULL DEFAULT '',
	stop_reason TEXT,
	error TEXT,
	tool_call_count INTEGER NOT NULL DEFAULT 0,
	usage_json TEXT,
	started_at TEXT NOT NULL,
	completed_at TEXT
);

CREATE TABLE IF NOT EXISTS run_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	session_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS permission_requests (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	tool_name TEXT NOT NULL,
	kind TEXT NOT NULL,
	details_json TEXT NOT NULL,
	status TEXT NOT NULL,
	selected_option_id TEXT,
	resolution_reason TEXT,
	created_at TEXT NOT NULL,
	resolved_at TEXT
);

CREATE TABLE IF NOT EXISTS provider_catalogs (
	provider_id TEXT PRIMARY KEY,
	catalog_json TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_runs_session_started ON runs(session_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_run_events_run_id ON run_events(run_id, id ASC);
CREATE INDEX IF NOT EXISTS idx_permission_requests_status_created ON permission_requests(status, created_at ASC);
`

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaSQL); err != nil {
		return err
	}
	// Backfill columns for existing SQLite databases created before newer fields.
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE sessions ADD COLUMN effort TEXT`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE sessions ADD COLUMN checklist_json TEXT`)
	return nil
}
