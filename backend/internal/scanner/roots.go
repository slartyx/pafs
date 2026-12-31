package scanner

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/jackc/pgx/v5"
)

// A merged library shows several roots as one tree: the same path is one row in folders, and
// tracks.root_idx says which root a file is in. A dir that moves from one root to another (another
// disk) therefore keeps its folder and its date, only the place of its tracks changes:
//   - adopt: the files are found at the new place first and are gone from the old one. The tracks
//     follow, no tags are read and their ids, plays, favorites and ai vectors stay.
//   - sweepRoots: tracks at a place this scan did not find are removed. Favorites and the like go to
//     the same file in another root, when there is one.

// seenRoots notes which folders of the merged libraries this scan found in which root.
type seenRoots struct {
	mu sync.Mutex
	m  map[rootDir]struct{}
}

type rootDir struct {
	folder int64
	root   int16
}

func (s *seenRoots) add(root int16, folders ...int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[rootDir]struct{}{}
	}
	for _, id := range folders {
		s.m[rootDir{id, root}] = struct{}{}
	}
}

func (s *seenRoots) has(folder int64, root int16) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.m[rootDir{folder, root}]
	return ok
}

// goneFrom reports whether file name of dir t is not in another root of its library (one stat). A
// root this scan could not read counts as gone: its disk is not asked again for every dir.
func (r *run) goneFrom(t dirTask, root int16, name string) bool {
	if root < 0 || int(root) >= len(t.lib.roots) || t.lib.down[root] {
		return true
	}
	p := filepath.Join(t.lib.roots[root], filepath.FromSlash(t.rel), name)
	return errors.Is(r.io(p, func() error { _, err := os.Stat(p); return err }), fs.ErrNotExist)
}

// adopt points tracks of a moved dir to the root their files are in now. Should the old root only
// have been away for a moment, nothing is lost: the files at the new place are the same.
func (r *run) adopt(ctx context.Context, folderID int64, to int16, from map[int16][]int64) error {
	for old, ids := range from {
		err := pgx.BeginFunc(ctx, r.s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE tracks SET root_idx = $2, updated_at = now() WHERE id = ANY($1)`, ids, to); err != nil {
				return err
			}
			// the analysis may have failed because the file was not there any more
			if _, err := tx.Exec(ctx, `DELETE FROM emb_failures WHERE track_id = ANY($1)`, ids); err != nil {
				return err
			}
			return moveCover(ctx, tx, []int64{folderID}, []int16{old}, []int16{to})
		})
		if err != nil {
			return err
		}
		r.s.c.updated.Add(int64(len(ids)))
	}
	return nil
}

// moveCover keeps "file:<root>/<name>" in folders.cover right.
func moveCover(ctx context.Context, tx pgx.Tx, folders []int64, from, to []int16) error {
	_, err := tx.Exec(ctx, `UPDATE folders f SET cover = 'file:' || m.new || substr(f.cover, length('file:' || m.old) + 1)
		FROM unnest($1::bigint[], $2::smallint[], $3::smallint[]) AS m(id, old, new)
		WHERE f.id = m.id AND starts_with(f.cover, 'file:' || m.old || '/')`, folders, from, to)
	return err
}

// sweepRoots removes the tracks of a merged library whose dir this scan did not find in their root.
// When something could not be read (onlyFound: an offline disk, a read error), only those go that this
// scan found in another root: a dir that moved off a failing disk must not show up twice. Should the
// disk come back with a copy of its own, the next scan adds it again.
func (r *run) sweepRoots(ctx context.Context, lib *library, onlyFound bool) error {
	if len(lib.roots) < 2 {
		return nil
	}
	rows, err := r.s.pool.Query(ctx, `SELECT DISTINCT t.folder_id, t.root_idx FROM tracks t JOIN folders f ON f.id = t.folder_id
		WHERE f.library_id = $1`, lib.id)
	if err != nil {
		return err
	}
	var gone []int64 // folders with tracks in a root they were not found in
	found := map[int64]bool{}
	var id int64
	var root int16
	if _, err := pgx.ForEachRow(rows, []any{&id, &root}, func() error {
		if !r.seen.has(id, root) {
			gone = append(gone, id)
		} else {
			found[id] = true
		}
		return nil
	}); err != nil {
		return err
	}
	if onlyFound {
		gone = slices.DeleteFunc(gone, func(id int64) bool { return !found[id] })
	}
	if len(gone) == 0 {
		return nil
	}
	slices.Sort(gone)
	gone = slices.Compact(gone)
	var removed, moved int64
	for ids := range slices.Chunk(gone, 500) {
		n, m, err := r.sweepRootDirs(ctx, ids, onlyFound)
		if err != nil {
			return err
		}
		removed += n
		moved += m
	}
	r.s.c.removed.Add(removed)
	if removed > 0 {
		slog.Info("tracks of moved dirs removed from their old root", "library", lib.name, "dirs", len(gone), "tracks", removed, "foundElsewhere", moved)
	}
	return nil
}

func (r *run) sweepRootDirs(ctx context.Context, folders []int64, onlyFound bool) (removed, moved int64, err error) {
	type file struct {
		id, folder int64
		root       int16
		name       string
		size       int64
	}
	type key struct {
		folder int64
		name   string
	}
	rows, err := r.s.pool.Query(ctx, `SELECT id, folder_id, root_idx, filename, size FROM tracks WHERE folder_id = ANY($1)`, folders)
	if err != nil {
		return 0, 0, err
	}
	var dead []file
	live := map[key]file{}
	var f file
	if _, err := pgx.ForEachRow(rows, []any{&f.id, &f.folder, &f.root, &f.name, &f.size}, func() error {
		if !r.seen.has(f.folder, f.root) {
			dead = append(dead, f)
		} else if o, ok := live[key{f.folder, f.name}]; !ok || f.root < o.root {
			live[key{f.folder, f.name}] = f
		}
		return nil
	}); err != nil {
		return 0, 0, err
	}

	var all, from, to, coverDirs []int64
	var coverFrom, coverTo []int16
	covers := map[rootDir]bool{}
	slices.SortFunc(dead, func(a, b file) int { return cmp.Compare(a.id, b.id) })
	for _, d := range dead {
		n, ok := live[key{d.folder, d.name}]
		if onlyFound && (!ok || n.size != d.size) {
			continue
		}
		all = append(all, d.id)
		if !ok {
			continue
		}
		from, to = append(from, d.id), append(to, n.id)
		if k := (rootDir{d.folder, d.root}); !covers[k] {
			covers[k] = true
			coverDirs, coverFrom, coverTo = append(coverDirs, d.folder), append(coverFrom, d.root), append(coverTo, n.root)
		}
	}
	if len(all) == 0 {
		return 0, 0, nil
	}
	err = pgx.BeginFunc(ctx, r.s.pool, func(tx pgx.Tx) error {
		if len(from) > 0 {
			for _, q := range moveTrackRefs {
				if _, err := tx.Exec(ctx, q, from, to); err != nil {
					return err
				}
			}
			if err := moveCover(ctx, tx, coverDirs, coverFrom, coverTo); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM tracks WHERE id = ANY($1)`, all)
		return err
	})
	return int64(len(all)), int64(len(from)), err
}

// moveTrackRefs moves what belongs to track $1[i] to track $2[i]: every table that refers to tracks,
// except emb_failures (the new place gets a new try).
var moveTrackRefs = []string{
	`INSERT INTO fav_tracks (user_id, track_id, created_at)
		SELECT x.user_id, m.new, min(x.created_at) FROM ` + refMap + ` JOIN fav_tracks x ON x.track_id = m.old GROUP BY 1, 2
		ON CONFLICT DO NOTHING`,
	`UPDATE plays x SET track_id = m.new FROM ` + refMap + ` WHERE x.track_id = m.old`,
	`UPDATE playlist_tracks x SET track_id = m.new FROM ` + refMap + ` WHERE x.track_id = m.old`,
	`UPDATE wanted x SET found_track_id = m.new FROM ` + refMap + ` WHERE x.found_track_id = m.old`,
	`UPDATE audiobook_progress x SET track_id = m.new FROM ` + refMap + ` WHERE x.track_id = m.old`,
	// the ai vector, when the file is the same and has none yet
	`UPDATE emb_clap x SET track_id = m.new FROM (SELECT DISTINCT ON (m.new) m.old, m.new FROM ` + refMap + `
			JOIN emb_clap o ON o.track_id = m.old JOIN tracks t ON t.id = m.new AND t.size = o.file_size AND t.mtime = o.file_mtime
			WHERE NOT EXISTS (SELECT 1 FROM emb_clap e WHERE e.track_id = m.new) ORDER BY m.new, m.old) m
		WHERE x.track_id = m.old`,
}

const refMap = `unnest($1::bigint[], $2::bigint[]) AS m(old, new)`
