package store

import (
	"context"
	"encoding/json"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

func (s *Store) SaveProviderCatalog(ctx context.Context, providerID string, cat domain.ProviderCatalog) error {
	raw, err := json.Marshal(cat)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO provider_catalogs (provider_id, catalog_json, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(provider_id) DO UPDATE SET
			catalog_json = excluded.catalog_json,
			updated_at = excluded.updated_at
	`, providerID, string(raw), formatTime(domain.NowUTC()))
	return err
}

func (s *Store) LoadProviderCatalogs(ctx context.Context) (map[string]domain.ProviderCatalog, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT provider_id, catalog_json FROM provider_catalogs
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]domain.ProviderCatalog)
	for rows.Next() {
		var providerID, raw string
		if err := rows.Scan(&providerID, &raw); err != nil {
			return nil, err
		}
		var cat domain.ProviderCatalog
		if err := json.Unmarshal([]byte(raw), &cat); err != nil {
			continue
		}
		out[providerID] = cat
	}
	return out, rows.Err()
}
