package db

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"plainaudiofs/internal/release"
)

// BackfillLang sets folders.lang for the releases indexed before it existed (0018), once: it reads
// the release names from the index in batches of 5000 (no access to the shares) and is recorded
// in backfills. New and reparsed releases get their language from the scanner.
func BackfillLang(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	return backfill(ctx, pool, "lang", func(ctx context.Context) (int, error) {
		n := 0
		var last int64
		for {
			rows, err := pool.Query(ctx, `SELECT id, name FROM folders WHERE is_release AND id > $1 ORDER BY id LIMIT 5000`, last)
			if err != nil {
				return n, err
			}
			var ids []int64
			var langs []string
			count := 0
			var id int64
			var name string
			_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error {
				count++
				last = id
				if l := release.Lang(name); l != "" {
					ids, langs = append(ids, id), append(langs, l)
				}
				return nil
			})
			if err != nil {
				return n, err
			}
			if len(ids) > 0 {
				if _, err := pool.Exec(ctx, `UPDATE folders f SET lang = u.lang
					FROM unnest($1::bigint[], $2::text[]) AS u(id, lang) WHERE f.id = u.id`, ids, langs); err != nil {
					return n, err
				}
				n += len(ids)
			}
			if count < 5000 {
				return n, nil
			}
		}
	})
}

// backfill runs fill once per name, under the migration lock.
func backfill(ctx context.Context, pool *pgxpool.Pool, name string, fill func(context.Context) (int, error)) (int, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(7231001)`); err != nil {
		return 0, err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(7231001)`)
	var done bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM backfills WHERE name = $1)`, name).Scan(&done); err != nil || done {
		return 0, err
	}
	n, err := fill(ctx)
	if err != nil {
		return n, err
	}
	_, err = conn.Exec(ctx, `INSERT INTO backfills (name) VALUES ($1)`, name)
	return n, err
}
