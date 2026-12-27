package db

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"plainaudiofs/internal/config"
	"plainaudiofs/internal/normalize"
)

// Libraries are managed in the web UI. LIBRARIES from the environment only seeds an empty
// database on the first start; afterwards the database is the source of truth.

// Library kinds: audiobook libraries stay out of the music views and keep a listening position.
const (
	KindMusic     = "music"
	KindAudiobook = "audiobook"
)

var ErrLibraryExists = errors.New("a library with this name already exists")

type LibraryRow struct {
	ID         int      `json:"id"`
	Name       string   `json:"name"`
	Roots      []string `json:"roots"`
	LabelDirs  bool     `json:"labelDirs"`
	ArtistDirs bool     `json:"artistDirs"`
	Kind       string   `json:"kind"` // KindMusic or KindAudiobook
	Position   int      `json:"position"`
	Enabled    bool     `json:"enabled"`
	Folders    int64    `json:"folders"`
	Releases   int64    `json:"releases"`
	Tracks     int64    `json:"tracks"`
}

// SeedLibraries writes libs only when there is no library yet. It reports whether it did.
func SeedLibraries(ctx context.Context, pool *pgxpool.Pool, libs []config.Library) (bool, error) {
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM libraries`).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 || len(libs) == 0 {
		return false, nil
	}
	return true, SyncLibraries(ctx, pool, libs)
}

func ListLibraries(ctx context.Context, pool *pgxpool.Pool) ([]LibraryRow, error) {
	rows, err := pool.Query(ctx, `
		SELECT l.id, l.name, l.roots, l.label_dirs, l.artist_dirs, l.kind, l.position, l.enabled,
			(SELECT count(*) FROM folders f WHERE f.library_id = l.id),
			(SELECT count(*) FROM folders f WHERE f.library_id = l.id AND f.is_release),
			(SELECT coalesce(sum(f.track_count), 0) FROM folders f WHERE f.library_id = l.id)
		FROM libraries l ORDER BY l.position, l.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LibraryRow, error) {
		var l LibraryRow
		err := r.Scan(&l.ID, &l.Name, &l.Roots, &l.LabelDirs, &l.ArtistDirs, &l.Kind, &l.Position, &l.Enabled, &l.Folders, &l.Releases, &l.Tracks)
		return l, err
	})
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func CreateLibrary(ctx context.Context, pool *pgxpool.Pool, name string, roots []string, labelDirs, artistDirs bool, kind string) (int, error) {
	var id int
	err := pool.QueryRow(ctx, `
		INSERT INTO libraries (name, root, roots, label_dirs, position, enabled, artist_dirs, kind)
		SELECT $1, $2, $3, $4, (SELECT coalesce(max(position), -1) + 1 FROM libraries), true, $5, $6
		WHERE NOT EXISTS (SELECT 1 FROM libraries WHERE lower(name) = lower($1))
		RETURNING id`, name, roots[0], roots, labelDirs, artistDirs, kind).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) || isUnique(err) {
		return 0, ErrLibraryExists
	}
	return id, err
}

// UpdateLibrary changes name, roots, the kind and/or the folder mode (nil = unchanged; label and artist folders
// exclude each other, switching one on switches the other off). Reordered roots keep
// their tracks (root_idx is remapped); a removed root's tracks leave the index.
func UpdateLibrary(ctx context.Context, pool *pgxpool.Pool, id int, name *string, roots []string, labelDirs, artistDirs *bool, kind *string) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var old []string
		if err := tx.QueryRow(ctx, `SELECT roots FROM libraries WHERE id = $1 FOR UPDATE`, id).Scan(&old); err != nil {
			return err
		}
		if name != nil {
			var taken bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM libraries WHERE lower(name) = lower($1) AND id <> $2)`, *name, id).Scan(&taken); err != nil {
				return err
			}
			if taken {
				return ErrLibraryExists
			}
			if _, err := tx.Exec(ctx, `UPDATE libraries SET name = $2 WHERE id = $1`, id, *name); err != nil {
				return err
			}
			// the root folder carries the library name (breadcrumbs, folder tree)
			if _, err := tx.Exec(ctx, `UPDATE folders SET name = $2, sort_name = $3, search_text = $4
				WHERE library_id = $1 AND parent_id IS NULL`, id, *name, normalize.Natural(*name), normalize.Fold(*name)); err != nil {
				return err
			}
		}
		if kind != nil {
			if _, err := tx.Exec(ctx, `UPDATE libraries SET kind = $2 WHERE id = $1`, id, *kind); err != nil {
				return err
			}
		}
		if labelDirs != nil {
			if _, err := tx.Exec(ctx, `UPDATE libraries SET label_dirs = $2, artist_dirs = artist_dirs AND NOT $2 WHERE id = $1`, id, *labelDirs); err != nil {
				return err
			}
		}
		if artistDirs != nil {
			if _, err := tx.Exec(ctx, `UPDATE libraries SET artist_dirs = $2, label_dirs = label_dirs AND NOT $2 WHERE id = $1`, id, *artistDirs); err != nil {
				return err
			}
		}
		if roots != nil && strings.Join(roots, "\x00") != strings.Join(old, "\x00") {
			if _, err := tx.Exec(ctx, `UPDATE libraries SET roots = $2, root = $3 WHERE id = $1`, id, roots, roots[0]); err != nil {
				return err
			}
			if err := remapRoots(ctx, tx, id, old, roots); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteLibrary removes a library with all its folders, tracks and favorites of them.
func DeleteLibrary(ctx context.Context, pool *pgxpool.Pool, id int) error {
	tag, err := pool.Exec(ctx, `DELETE FROM libraries WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	if err == nil {
		// labels and artists that only belonged to this library
		_, err = pool.Exec(ctx, `
			UPDATE labels l SET release_count = (SELECT count(*) FROM folders f JOIN libraries lb ON lb.id = f.library_id
				WHERE f.label_id = l.id AND f.is_release AND lb.kind = 'music');
			UPDATE artists a SET release_count = (SELECT count(*) FROM folders f JOIN libraries lb ON lb.id = f.library_id
					WHERE f.artist_id = a.id AND f.is_release AND lb.kind = 'music'),
				book_count = (SELECT count(*) FROM folders f JOIN libraries lb ON lb.id = f.library_id
					WHERE f.artist_id = a.id AND f.is_release AND lb.kind = 'audiobook');
			DELETE FROM labels WHERE release_count = 0;
			DELETE FROM artists WHERE release_count = 0 AND book_count = 0;`)
	}
	return err
}

// ReorderLibraries sets the display order to the given ids (unknown ids are ignored).
func ReorderLibraries(ctx context.Context, pool *pgxpool.Pool, ids []int) error {
	_, err := pool.Exec(ctx, `UPDATE libraries l SET position = o.pos - 1
		FROM unnest($1::int[]) WITH ORDINALITY AS o(id, pos) WHERE o.id = l.id`, ids)
	return err
}
