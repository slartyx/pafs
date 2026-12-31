package scanner

import (
	"context"
	"log/slog"
)

// Per-folder statistics. A release with CD1/CD2 subfolders gets the sum of its discs.
const updateStats = `
WITH own AS (
	SELECT folder_id, count(*) AS n, coalesce(sum(duration_ms), 0) AS d, sum(size) AS sz,
		bit_or(CASE format WHEN 2 THEN 2 ELSE 1 END)::smallint AS fm,
		avg(bitrate_kbps)::int AS br, max(sample_rate) AS sr, max(bit_depth)::smallint AS bd,
		mode() WITHIN GROUP (ORDER BY genre) AS g
	FROM tracks GROUP BY folder_id
), rel AS (
	SELECT CASE WHEN f.is_disc THEN f.parent_id ELSE f.id END AS rid,
		sum(o.n) AS n, sum(o.d) AS d, sum(o.sz) AS sz, bit_or(o.fm)::smallint AS fm,
		(sum(o.br::bigint * o.n) / nullif(sum(o.n), 0))::int AS br, max(o.sr) AS sr, max(o.bd) AS bd, min(o.g) AS g
	FROM own o JOIN folders f ON f.id = o.folder_id
	GROUP BY 1
), calc AS (
	SELECT f.id, coalesce(o.n, 0)::int AS track_count, coalesce(r.n, 0)::int AS rel_tracks,
		coalesce(r.d, 0)::bigint AS rel_duration_ms, coalesce(r.sz, 0)::bigint AS rel_size,
		coalesce(r.fm, 0)::smallint AS formats, r.br, r.sr, r.bd,
		-- an audiobook keeps its genre: the server works it out from the tags, the names and online (api/metadata.go)
		CASE WHEN lb.kind = 'audiobook' THEN f.genre ELSE coalesce(r.g, f.genre_hint) END AS g
	FROM folders f JOIN libraries lb ON lb.id = f.library_id LEFT JOIN own o ON o.folder_id = f.id LEFT JOIN rel r ON r.rid = f.id
)
UPDATE folders f SET track_count = c.track_count, rel_tracks = c.rel_tracks, rel_duration_ms = c.rel_duration_ms,
	rel_size = c.rel_size, formats = c.formats, bitrate_kbps = c.br, sample_rate = c.sr, bit_depth = c.bd, genre = c.g
FROM calc c
WHERE c.id = f.id AND (f.track_count, f.rel_tracks, f.rel_duration_ms, f.rel_size, f.formats, f.bitrate_kbps,
	f.sample_rate, f.bit_depth, f.genre) IS DISTINCT FROM (c.track_count, c.rel_tracks, c.rel_duration_ms,
	c.rel_size, c.formats, c.br, c.sr, c.bd, c.g)`

// A folder is a release when it holds audio itself, or only CD1/CD2-style folders with audio.
// A folder with discs AND other music folders (e.g. orphaned CD1/CD2 next to releases) is not.
const updateReleaseFlag = `
UPDATE folders SET is_release = x.v
FROM (
	SELECT f.id, (NOT f.is_disc AND f.depth > 0 AND f.rel_tracks > 0 AND (f.track_count > 0 OR NOT EXISTS (
		SELECT 1 FROM folders c WHERE c.parent_id = f.id AND NOT c.is_disc AND (c.track_count > 0 OR c.rel_tracks > 0 OR c.has_audio)
	))) AS v FROM folders f
) x
WHERE x.id = folders.id AND folders.is_release <> x.v`

// has_audio: true for every folder with audio somewhere below it. Folders without it are hidden.
const updateHasAudio = `
WITH RECURSIVE up AS (
	SELECT id, parent_id FROM folders WHERE track_count > 0
	UNION
	SELECT p.id, p.parent_id FROM folders p JOIN up ON p.id = up.parent_id
), v AS (
	SELECT f.id, (u.id IS NOT NULL) AS has FROM folders f LEFT JOIN (SELECT DISTINCT id FROM up) u ON u.id = f.id
)
UPDATE folders f SET has_audio = v.has FROM v WHERE v.id = f.id AND f.has_audio <> v.has`

const updateChildCount = `
WITH c AS (
	SELECT parent_id AS id, count(*)::int AS n, (count(*) FILTER (WHERE NOT is_release AND NOT is_disc))::int AS d
	FROM folders WHERE has_audio AND parent_id IS NOT NULL GROUP BY parent_id
), v AS (SELECT f.id, coalesce(c.n, 0) AS n, coalesce(c.d, 0) AS d FROM folders f LEFT JOIN c ON c.id = f.id)
UPDATE folders f SET child_count = v.n, dir_count = v.d FROM v
WHERE v.id = f.id AND (f.child_count <> v.n OR f.dir_count <> v.d)`

// release counts of labels and artists, and the dir date of their newest release (sort by date).
// Only music counts: a label left with audiobooks alone goes (audiobook libraries have no labels),
// an author keeps the audiobooks in book_count and stays out of the artist lists.
const updateLabelCounts = `
WITH c AS (SELECT f.label_id AS id, count(*)::int AS n, max(f.dir_mtime) AS d FROM folders f
	JOIN libraries lb ON lb.id = f.library_id
	WHERE f.is_release AND f.label_id IS NOT NULL AND lb.kind = 'music' GROUP BY f.label_id),
v AS (SELECT l.id, coalesce(c.n, 0) AS n, coalesce(c.d, 'epoch') AS d FROM labels l LEFT JOIN c ON c.id = l.id)
UPDATE labels l SET release_count = v.n, latest_at = v.d FROM v
WHERE v.id = l.id AND (l.release_count <> v.n OR l.latest_at <> v.d)`

const updateArtistCounts = `
WITH c AS (SELECT f.artist_id AS id, (count(*) FILTER (WHERE lb.kind = 'music'))::int AS n,
		(count(*) FILTER (WHERE lb.kind = 'audiobook'))::int AS b, max(f.dir_mtime) FILTER (WHERE lb.kind = 'music') AS d
	FROM folders f JOIN libraries lb ON lb.id = f.library_id
	WHERE f.is_release AND f.artist_id IS NOT NULL GROUP BY f.artist_id),
v AS (SELECT a.id, coalesce(c.n, 0) AS n, coalesce(c.b, 0) AS b, coalesce(c.d, 'epoch') AS d FROM artists a LEFT JOIN c ON c.id = a.id)
UPDATE artists a SET release_count = v.n, book_count = v.b, latest_at = v.d FROM v
WHERE v.id = a.id AND (a.release_count <> v.n OR a.book_count <> v.b OR a.latest_at <> v.d)`

const deleteUnusedArtists = `DELETE FROM artists WHERE release_count = 0 AND book_count = 0`

// Tag values of a changed release (its own tracks plus its disc folders).
const releaseTags = `
SELECT f.id, f.label_id IS NULL AND (SELECT kind FROM libraries WHERE id = f.library_id) = 'music',
	coalesce(f.rel_artist, ''), coalesce(f.artist_source = 1, false),
	coalesce((SELECT mode() WITHIN GROUP (ORDER BY t.label) FROM tracks t JOIN folders c ON c.id = t.folder_id
		WHERE (c.id = f.id OR (c.parent_id = f.id AND c.is_disc)) AND t.label IS NOT NULL), ''),
	coalesce((SELECT mode() WITHIN GROUP (ORDER BY t.album_artist) FROM tracks t JOIN folders c ON c.id = t.folder_id
		WHERE (c.id = f.id OR (c.parent_id = f.id AND c.is_disc)) AND t.album_artist IS NOT NULL), ''),
	(SELECT count(DISTINCT lower(t.artist)) FROM tracks t JOIN folders c ON c.id = t.folder_id
		WHERE (c.id = f.id OR (c.parent_id = f.id AND c.is_disc)) AND t.artist IS NOT NULL),
	coalesce((SELECT min(t.artist) FROM tracks t JOIN folders c ON c.id = t.folder_id
		WHERE (c.id = f.id OR (c.parent_id = f.id AND c.is_disc)) AND t.artist IS NOT NULL), '')
FROM folders f
WHERE f.is_release AND f.id IN (
	SELECT unnest($1::bigint[])
	UNION SELECT parent_id FROM folders WHERE id = ANY($1) AND is_disc)`

func (r *run) finalize(ctx context.Context) error {
	s := r.s
	s.setPhase("sweeping removed folders")
	for _, lib := range r.libs {
		if lib.skipped.Load() || lib.readErrs.Load() > 0 {
			slog.Warn("sweep skipped for library because of read errors", "library", lib.name, "errors", lib.readErrs.Load())
			if err := r.sweepRoots(ctx, lib, true); err != nil {
				return err
			}
			continue
		}
		var dirs, tracks int64
		err := s.pool.QueryRow(ctx, `
			WITH d AS (DELETE FROM folders WHERE library_id = $1 AND seen_scan <> $2 RETURNING track_count)
			SELECT count(*), coalesce(sum(track_count), 0) FROM d`, lib.id, r.id).Scan(&dirs, &tracks)
		if err != nil {
			return err
		}
		s.c.dirsRemoved.Add(dirs)
		s.c.removed.Add(tracks)
		if err := r.sweepRoots(ctx, lib, false); err != nil {
			return err
		}
	}

	if err := r.refreshFolders(ctx, true); err != nil {
		return err
	}

	s.setPhase("labels and artists from tags")
	if err := r.fillFromTags(ctx); err != nil {
		return err
	}

	s.setPhase("label and artist counts")
	for _, q := range []string{updateLabelCounts, updateArtistCounts,
		`DELETE FROM labels WHERE release_count = 0`, deleteUnusedArtists} {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	s.setPhase("library statistics")
	return s.RefreshStats(ctx)
}

// RefreshStats rewrites library_stats from the index (one pass over tracks; no share access).
func (s *Scanner) RefreshStats(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, updateLibraryStats)
	return err
}

const updateLibraryStats = `
INSERT INTO library_stats (library_id, dirs, releases, tracks, duration_ms, size_bytes, updated_at)
SELECT l.id, coalesce(f.dirs, 0), coalesce(f.releases, 0), coalesce(t.tracks, 0), coalesce(t.d, 0), coalesce(t.sz, 0), now()
FROM libraries l
LEFT JOIN (SELECT library_id, count(*) FILTER (WHERE has_audio) AS dirs, count(*) FILTER (WHERE is_release) AS releases
	FROM folders GROUP BY library_id) f ON f.library_id = l.id
LEFT JOIN (SELECT f.library_id, count(*) AS tracks, sum(coalesce(t.duration_ms, 0)) AS d, sum(t.size) AS sz
	FROM tracks t JOIN folders f ON f.id = t.folder_id GROUP BY f.library_id) t ON t.library_id = l.id
ON CONFLICT (library_id) DO UPDATE SET dirs = EXCLUDED.dirs, releases = EXCLUDED.releases, tracks = EXCLUDED.tracks,
	duration_ms = EXCLUDED.duration_ms, size_bytes = EXCLUDED.size_bytes, updated_at = EXCLUDED.updated_at`

// Recount recomputes folder counters, release flags, visibility and label/artist counts from the
// index alone, without touching the shares. Used after a library root was removed.
func (s *Scanner) Recount(ctx context.Context) error {
	for _, q := range []string{updateStats, updateReleaseFlag, updateHasAudio, updateChildCount, clearNonReleases,
		updateLabelCounts, updateArtistCounts, `DELETE FROM labels WHERE release_count = 0`, deleteUnusedArtists,
		updateLibraryStats} {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// RecountKinds follows a library that changed its kind (music/audiobook), from the index alone: the
// releases of an audiobook library lose their labels, and the label and artist counts are redone.
func (s *Scanner) RecountKinds(ctx context.Context) error {
	for _, q := range []string{
		`UPDATE folders f SET label_id = NULL, label_source = NULL FROM libraries lb
			WHERE lb.id = f.library_id AND lb.kind = 'audiobook' AND f.label_id IS NOT NULL`,
		updateLabelCounts, updateArtistCounts, `DELETE FROM labels WHERE release_count = 0`, deleteUnusedArtists} {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

var folderSteps = []struct{ phase, sql string }{
	{"folder statistics", updateStats},
	{"release flags", updateReleaseFlag},
	{"visible folders", updateHasAudio},
	{"child counts", updateChildCount},
}

// refreshFolders recomputes counters, release flags and visibility. Finalize runs it once at the
// end; during a long scan it also runs every 90 s (without deleting anything) so a first import
// of a big collection fills the UI while it is running.
func (r *run) refreshFolders(ctx context.Context, final bool) error {
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	for _, st := range folderSteps {
		if final {
			r.s.setPhase(st.phase)
		}
		if _, err := r.s.pool.Exec(ctx, st.sql); err != nil {
			return err
		}
	}
	if final {
		// only at the end: mid-scan a release may still wait for its tracks to be written
		if _, err := r.s.pool.Exec(ctx, clearNonReleases); err != nil {
			return err
		}
	}
	return nil
}

// Folders that are no release (any more) lose the release fields the walker may have set.
const clearNonReleases = `
UPDATE folders SET rel_artist = NULL, rel_title = NULL, catno = NULL, rel_source = NULL, rel_year = NULL,
	rel_group = NULL, artist_id = NULL, label_id = NULL, label_source = NULL, genre_hint = NULL, artist_source = NULL, lang = NULL
WHERE NOT is_release AND (rel_title IS NOT NULL OR label_id IS NOT NULL OR artist_id IS NOT NULL OR genre_hint IS NOT NULL
	OR lang IS NOT NULL)`

// fillFromTags uses the tags of changed releases: the album artist (or a single track artist)
// is the release artist, and the LABEL/TPUB tag fills in when no folder, [ZS] dir or NFO named one
// (not in audiobook libraries: their publishers are no labels).
func (r *run) fillFromTags(ctx context.Context) error {
	s := r.s
	ids := make([]int64, 0, len(r.changed))
	for id := range r.changed {
		ids = append(ids, id)
	}
	for len(ids) > 0 {
		n := min(len(ids), 5000)
		chunk := ids[:n]
		ids = ids[n:]
		type relTags struct {
			id                int64
			noLabel           bool
			folderArtist      bool // artist library: the artist entity stays the folder's
			parsed, label, aa string
			artists           int64
			anyArtist         string
		}
		var list []relTags
		rows, err := s.pool.Query(ctx, releaseTags, chunk)
		if err != nil {
			return err
		}
		for rows.Next() {
			var t relTags
			if err := rows.Scan(&t.id, &t.noLabel, &t.parsed, &t.folderArtist, &t.label, &t.aa, &t.artists, &t.anyArtist); err != nil {
				rows.Close()
				return err
			}
			list = append(list, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, t := range list {
			artist := t.parsed
			switch {
			case t.aa != "":
				artist = t.aa
			case t.artists == 1:
				artist = t.anyArtist
			case artist == "" && t.artists > 1:
				artist = "Various Artists"
			}
			if artist != "" && artist != t.parsed && t.folderArtist {
				// only the shown name follows the tags (The Mighty Mighty Bosstones), not the grouping
				if _, err := s.pool.Exec(ctx, `UPDATE folders SET rel_artist = $2 WHERE id = $1`, t.id, artist); err != nil {
					return err
				}
			} else if artist != "" && artist != t.parsed {
				aid, err := s.artistID(ctx, artist)
				if err != nil {
					return err
				}
				if _, err := s.pool.Exec(ctx, `UPDATE folders SET rel_artist = $2, artist_id = $3 WHERE id = $1`, t.id, artist, aid); err != nil {
					return err
				}
			}
			if t.noLabel && t.label != "" {
				lid, err := s.namedLabelID(ctx, t.label, "")
				if err != nil {
					return err
				}
				if _, err := s.pool.Exec(ctx, `UPDATE folders SET label_id = $2, label_source = $3 WHERE id = $1`, t.id, lid, labelFromTag); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
