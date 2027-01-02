// Package db opens the connection pool and applies the embedded migrations.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"plainaudiofs/internal/config"
)

//go:embed migrations/*.sql
var migrations embed.FS

// SearchIndexes are dropped before a first import into an empty library and rebuilt afterwards:
// building a GIN index in one go is far faster than a million single updates.
var SearchIndexes = map[string]string{
	"tracks_search_trgm":  `CREATE INDEX IF NOT EXISTS tracks_search_trgm ON tracks USING gin (search_text gin_trgm_ops)`,
	"folders_search_trgm": `CREATE INDEX IF NOT EXISTS folders_search_trgm ON folders USING gin (search_text gin_trgm_ops) WHERE has_audio`,
}

// Connect retries until the database answers or ctx ends (the app container may start before Postgres).
func Connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	if cfg.MaxConns < 16 {
		cfg.MaxConns = 16
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = "pafs"
	for attempt := 1; ; attempt++ {
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err == nil {
			if err = pool.Ping(ctx); err == nil {
				return pool, nil
			}
			pool.Close()
		}
		slog.Warn("database not reachable yet", "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("database: %w", err)
		case <-time.After(2 * time.Second):
		}
	}
}

// Migrate applies every embedded migration that has not run yet, under an advisory lock.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(7231001)`); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(7231001)`)
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version int PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, f := range files {
		base := strings.TrimPrefix(f, "migrations/")
		v, err := strconv.Atoi(strings.SplitN(base, "_", 2)[0])
		if err != nil {
			return fmt.Errorf("migration %s: bad version", base)
		}
		var done bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, v).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		sql, err := migrations.ReadFile(f)
		if err != nil {
			return err
		}
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, v)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", base, err)
		}
		slog.Info("migration applied", "version", v, "file", base)
	}
	return nil
}

// EnsureSearchIndexes recreates search indexes a crashed first import may have left dropped.
func EnsureSearchIndexes(ctx context.Context, pool *pgxpool.Pool) error {
	for name, ddl := range SearchIndexes {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			slog.Info("building search index", "index", name)
			if _, err := pool.Exec(ctx, ddl); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	return nil
}

// remapRoots keeps tracks.root_idx right when the roots of a library are reordered in LIBRARIES,
// and removes the tracks of a root that was taken out of the library.
func remapRoots(ctx context.Context, tx pgx.Tx, libID int, old, roots []string) error {
	pos := map[string]int{}
	for i, r := range roots {
		pos[r] = i
	}
	from, to := []int16{}, []int16{}
	var gone []int16
	for i, r := range old {
		j, ok := pos[r]
		switch {
		case !ok:
			gone = append(gone, int16(i))
		case j != i:
			from, to = append(from, int16(i)), append(to, int16(j))
		}
	}
	if len(gone) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM tracks t USING folders f
			WHERE f.id = t.folder_id AND f.library_id = $1 AND t.root_idx = ANY($2)`, libID, gone); err != nil {
			return err
		}
		// the totals are wrong from here on: without them they are counted until the next recount
		if _, err := tx.Exec(ctx, `DELETE FROM library_stats WHERE library_id = $1`, libID); err != nil {
			return err
		}
		slog.Warn("root removed from library: its tracks were dropped from the index", "library", libID, "roots", gone)
	}
	if len(from) > 0 {
		// two steps through negative numbers so swapped indexes never collide on the unique key
		if _, err := tx.Exec(ctx, `UPDATE tracks t SET root_idx = -1 - m.to_idx
			FROM folders f, unnest($2::smallint[], $3::smallint[]) AS m(from_idx, to_idx)
			WHERE f.id = t.folder_id AND f.library_id = $1 AND t.root_idx = m.from_idx`, libID, from, to); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tracks t SET root_idx = -1 - t.root_idx FROM folders f
			WHERE f.id = t.folder_id AND f.library_id = $1 AND t.root_idx < 0`, libID); err != nil {
			return err
		}
	}
	return nil
}

// SyncLibraries writes the configured libraries to the database. Libraries no longer
// configured are disabled, not deleted, so a typo in LIBRARIES does not wipe their index.
func SyncLibraries(ctx context.Context, pool *pgxpool.Pool, libs []config.Library) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE libraries SET enabled = false`); err != nil {
			return err
		}
		for i, l := range libs {
			var id int
			var old []string
			err := tx.QueryRow(ctx, `SELECT id, roots FROM libraries WHERE name = $1`, l.Name).Scan(&id, &old)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO libraries (name, root, roots, label_dirs, position, enabled, artist_dirs) VALUES ($1, $2, $3, $4, $5, true, $6)
				ON CONFLICT (name) DO UPDATE SET root = EXCLUDED.root, roots = EXCLUDED.roots, label_dirs = EXCLUDED.label_dirs, artist_dirs = EXCLUDED.artist_dirs,
					position = EXCLUDED.position, enabled = true`,
				l.Name, l.Roots[0], l.Roots, l.LabelDirs, i, l.ArtistDirs)
			if err != nil {
				return err
			}
			if id != 0 {
				if err := remapRoots(ctx, tx, id, old, l.Roots); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
