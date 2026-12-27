package db

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"plainaudiofs/internal/config"
)

// ApplySettings puts the server settings the admin changed in the web UI (server_settings) over
// the configuration from the environment. A stored value that is no longer valid is skipped.
func ApplySettings(ctx context.Context, pool *pgxpool.Pool, cfg *config.Config) (map[string]bool, error) {
	rows, err := pool.Query(ctx, `SELECT key, value FROM server_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := map[string]bool{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		if err := cfg.Set(k, v); err != nil {
			slog.Warn("server setting skipped", "key", k, "err", err)
			continue
		}
		stored[k] = true
	}
	return stored, rows.Err()
}
