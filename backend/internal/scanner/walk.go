package scanner

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/fsx"
	"plainaudiofs/internal/normalize"
	"plainaudiofs/internal/release"
)

const maxDepth = 64

type labelHint struct {
	name, code string
	source     int16
}

const (
	labelFromFolder int16 = 1
	labelFromTagDir int16 = 2
	labelFromNFO    int16 = 3
	labelFromTag    int16 = 4

	artistFromFolder int16 = 1 // folders.artist_source
)

type dirTask struct {
	lib      *library
	root     int16  // index into lib.roots: a merged library walks every root into the same folders
	rel      string // slash separated, relative to the root; "" is the root
	name     string
	parentID int64
	depth    int
	label    *labelHint // set below a label folder
	artist   string     // set below an artist folder (artist libraries)
}

type knownTrack struct {
	id    int64
	size  int64
	mtime int64 // unix microseconds, the precision Postgres keeps
	root  int16
}

// knownRelease is a release in the index, with the stored dates of its dir and its disc dirs.
type knownRelease struct {
	id    int64
	mtime time.Time
	old   bool // not changed for recentDays, and in no other root of a merged library
	discs map[string]time.Time
}

// processDir upserts one folder, diffs its audio files against the DB and returns its subdirectories.
func (r *run) processDir(ctx context.Context, t dirTask) []dirTask {
	s := r.s
	abs := filepath.Join(t.lib.roots[t.root], filepath.FromSlash(t.rel))
	s.current.Store(path.Join(t.lib.name, t.rel))
	var fi fs.FileInfo
	err := r.io(abs, func() (e error) { fi, e = os.Stat(abs); return })
	if err != nil {
		r.readError(t, err)
		return nil
	}
	var entries []fs.DirEntry
	err = r.io(abs, func() (e error) { entries, e = os.ReadDir(abs); return })
	if err != nil {
		r.readError(t, err)
		return nil
	}
	s.c.dirs.Add(1)
	mtime := fi.ModTime().UTC().Truncate(time.Microsecond)

	var audio, subdirs []fs.DirEntry
	var nfo, dirLabel, dirGenre string
	hasDiscChild := false
	for _, e := range entries {
		name := e.Name()
		typ := e.Type()
		if typ&fs.ModeSymlink != 0 && !s.cfg.FollowSymlinks {
			continue
		}
		if typ&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			// a Windows NTFS junction or a followed symlink: what is behind it?
			err := r.io(filepath.Join(abs, name), func() (e2 error) { typ, e2 = fsx.EntryType(abs, e, s.cfg.FollowSymlinks); return })
			if err != nil {
				// broken link (e.g. its drive is not mounted): a read error, so nothing below it is swept
				r.readError(dirTask{lib: t.lib, root: t.root, rel: path.Join(t.rel, name)}, err)
				continue
			}
		}
		switch {
		case typ.IsDir():
			if l, ok := release.TagDirLabel(name); ok {
				dirLabel = l
				continue
			}
			if g, ok := release.TagDirGenre(name); ok {
				dirGenre = g
				continue
			}
			if g, ok := release.ZipscriptGenre(name); ok { // -[100%]-[… tracks - Rock 2007 …]-
				if dirGenre == "" {
					dirGenre = g
				}
				continue
			}
			if s.cfg.HideDirs.MatchString(name) || release.IsClosedMarker(name) {
				continue
			}
			subdirs = append(subdirs, e)
			if release.IsDisc(name) {
				hasDiscChild = true
			}
		case typ.IsRegular():
			switch strings.ToLower(filepath.Ext(name)) {
			case ".mp3", ".flac":
				audio = append(audio, e)
			case ".nfo":
				if nfo == "" {
					nfo = name
				}
			}
		}
	}

	isDisc := t.depth >= 2 && release.IsDisc(t.name)
	var parent any
	if t.parentID != 0 {
		parent = t.parentID
	}
	var id int64
	var oldMtime *time.Time
	var pending int16
	var moved bool // its tracks are in another root of a merged library
	err = s.pool.QueryRow(ctx, `
		WITH old AS (SELECT dir_mtime FROM folders WHERE library_id = $1 AND path = $2)
		INSERT INTO folders (library_id, parent_id, path, name, sort_name, search_text, depth, dir_mtime, seen_scan, is_disc, added_at, files_pending)
		VALUES ($1, $3, $2, $4, $5, $6, $7, $8, $9, $10, LEAST($8, now()), $11)
		ON CONFLICT (library_id, path) DO UPDATE SET parent_id = EXCLUDED.parent_id, name = EXCLUDED.name,
			sort_name = EXCLUDED.sort_name, search_text = EXCLUDED.search_text, depth = EXCLUDED.depth,
			-- see pending.go: the new date alone must not make the dir look complete
			files_pending = CASE WHEN folders.dir_mtime = EXCLUDED.dir_mtime THEN folders.files_pending ELSE EXCLUDED.files_pending END,
			dir_mtime = EXCLUDED.dir_mtime, seen_scan = EXCLUDED.seen_scan, is_disc = EXCLUDED.is_disc,
			-- changed: look again, but a cover the admin added by hand stays
			cover = CASE WHEN folders.dir_mtime = EXCLUDED.dir_mtime OR folders.cover LIKE 'upload:%' THEN folders.cover END
		RETURNING id, (SELECT dir_mtime FROM old), files_pending,
			$12 AND EXISTS (SELECT 1 FROM tracks WHERE folder_id = folders.id)
				AND NOT EXISTS (SELECT 1 FROM tracks WHERE folder_id = folders.id AND root_idx = $13)`,
		t.lib.id, t.rel, parent, t.name, normalize.Natural(t.name), normalize.Fold(t.name), t.depth, mtime, r.id, isDisc, pendingScans,
		len(t.lib.roots) > 1 && len(audio) > 0, t.root,
	).Scan(&id, &oldMtime, &pending, &moved)
	if err != nil {
		r.readError(t, err)
		return nil
	}

	if len(t.lib.roots) > 1 && len(audio) > 0 {
		r.seen.add(t.root, id)
	}
	r.pending.start(id, pending)
	defer func() {
		if ctx.Err() == nil { // stopped: the dir stays pending
			r.pending.done(id)
		}
	}()

	unchanged := r.mode != Complete && oldMtime != nil && oldMtime.Equal(mtime) && pending == 0 && !moved
	if !unchanged {
		// updateRelease resets artist/label to what the name says; finalize re-applies the tags
		r.diffFiles(ctx, t, id, abs, audio)
		r.markChanged(id)
		if err := r.updateRelease(ctx, t, id, abs, isDisc, len(audio) > 0, hasDiscChild, dirLabel, dirGenre, nfo); err != nil {
			r.readError(t, err)
			r.pending.unread(id)
		}
	} else {
		s.c.files.Add(int64(len(audio)))
	}

	if t.depth >= maxDepth {
		return nil
	}
	// A release that is already indexed is not opened again: releases do not change once they are
	// complete. Only the dates of its dir and its disc dirs are compared, so one that was still being
	// copied during the last scan is read once more. A quick scan leaves out the old ones: that
	// spares the share a stat for almost every release.
	var known map[string]*knownRelease
	var skipped []int64
	if r.mode != Complete && len(subdirs) > 0 {
		if known, err = r.knownReleases(ctx, t.lib, t.root, id); err != nil {
			r.readError(t, err)
			r.pending.unread(id)
			return nil
		}
	}
	var links map[string]int64
	if r.mode == Quick && len(subdirs) > 0 {
		if links, err = r.oldLinks(ctx, id); err != nil {
			r.readError(t, err)
			r.pending.unread(id)
			return nil
		}
	}
	children := make([]dirTask, 0, len(subdirs))
	for _, e := range subdirs {
		// in a label library, "_" folders on the label level are not labels (_incoming, _unsorted): skipped
		if (t.lib.labelDirs || t.lib.artistDirs) && t.depth == 0 && strings.HasPrefix(e.Name(), "_") {
			continue
		}
		if k := known[e.Name()]; k != nil && (r.mode == Quick && k.old || r.sameDates(filepath.Join(abs, e.Name()), k)) {
			skipped = append(skipped, k.id)
			continue
		}
		if link, ok := links[e.Name()]; ok {
			skipped = append(skipped, link)
			continue
		}
		c := dirTask{lib: t.lib, root: t.root, rel: path.Join(t.rel, e.Name()), name: e.Name(), parentID: id, depth: t.depth + 1, label: t.label, artist: t.artist}
		if t.lib.labelDirs && t.depth == 0 {
			n, code := release.LabelFolder(e.Name())
			c.label = &labelHint{name: n, code: code, source: labelFromFolder}
		}
		if t.lib.artistDirs && t.depth == 0 {
			c.artist = release.ArtistFolder(e.Name())
		}
		children = append(children, c)
	}
	r.pending.add(id, len(children)) // done once each was visited (walkAll)
	if len(skipped) > 0 {
		if err := r.markSeen(ctx, t, skipped); err != nil {
			// not marked: they would be swept, so the read error keeps the sweep off for this library
			r.readError(t, err)
			return children
		}
		s.c.skipped.Add(int64(len(skipped)))
	}
	return children
}

// sameDates compares the dates of a known release with the share. They come from a stat of the dir
// itself: the date in a listing is stale on NTFS (it only follows changes inside the dir much later),
// so it would hide new and removed files. One stat per dir instead of a listing and a stat per file;
// on an error the release is opened as usual.
func (r *run) sameDates(abs string, k *knownRelease) bool {
	same := func(p string, want time.Time) bool {
		var info fs.FileInfo
		err := r.io(p, func() (e error) { info, e = os.Stat(p); return })
		return err == nil && info.ModTime().UTC().Truncate(time.Microsecond).Equal(want)
	}
	if !same(abs, k.mtime) {
		return false
	}
	for name, mt := range k.discs { // files added to CD2 do not change the date of the release
		if !same(filepath.Join(abs, name), mt) {
			return false
		}
	}
	return true
}

// knownReleases: the releases below folder parentID in the index, by dir name. Not the ones an earlier
// scan did not finish (files_pending, of the dir or one below it like CD2), and in a merged library
// not the ones whose files are in another root: they moved here, or this root has files of its own.
func (r *run) knownReleases(ctx context.Context, lib *library, root int16, parentID int64) (map[string]*knownRelease, error) {
	rows, err := r.s.pool.Query(ctx, `
		SELECT f.id, f.name, f.dir_mtime, f.dir_mtime < now() - make_interval(days => $4)
				-- in two roots: one may be the empty rest of a move
				AND NOT ($2 AND (EXISTS (SELECT 1 FROM tracks t WHERE t.folder_id = f.id AND t.root_idx <> $3)
					OR EXISTS (SELECT 1 FROM folders d JOIN tracks t ON t.folder_id = d.id AND t.root_idx <> $3
						WHERE d.parent_id = f.id AND d.is_disc))),
			c.name, c.dir_mtime
		FROM folders f
			-- OFFSET 0: by index for each release, not by reading all folders for the few discs
			LEFT JOIN LATERAL (SELECT d.name, d.dir_mtime FROM folders d WHERE d.parent_id = f.id AND d.is_disc OFFSET 0) c ON true
		WHERE f.parent_id = $1 AND f.is_release AND f.files_pending = 0
			AND NOT EXISTS (SELECT 1 FROM folders p WHERE p.library_id = f.library_id AND p.files_pending > 0
				AND p.path >= (f.path || '/') COLLATE "C" AND p.path < (f.path || '0') COLLATE "C")
			AND (NOT $2 OR EXISTS (SELECT 1 FROM tracks t WHERE t.folder_id = f.id AND t.root_idx = $3)
				OR EXISTS (SELECT 1 FROM folders d JOIN tracks t ON t.folder_id = d.id AND t.root_idx = $3
					WHERE d.parent_id = f.id AND d.is_disc))`, parentID, len(lib.roots) > 1, root, recentDays)
	if err != nil {
		return nil, err
	}
	known := map[string]*knownRelease{}
	var id int64
	var name string
	var mt time.Time
	var old bool
	var disc *string
	var discMtime *time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &name, &mt, &old, &disc, &discMtime}, func() error {
		k := known[name]
		if k == nil {
			k = &knownRelease{id: id, mtime: mt.UTC(), old: old, discs: map[string]time.Time{}}
			known[name] = k
		}
		if disc != nil {
			k.discs[*disc] = discMtime.UTC()
			k.old = k.old && time.Since(*discMtime) > recentDays*24*time.Hour
		}
		return nil
	})
	return known, err
}

// oldLinks: dirs below folder parentID that are named like a release but hold no audio, by name. On
// an ftp site these are mostly links (ioFTPD keeps them as dirs with only its own file in them): a
// month dir that points to the releases in the label dirs. There can be thousands. Quick scans leave
// out those not changed for recentDays; full scans open them, in case one became a release.
func (r *run) oldLinks(ctx context.Context, parentID int64) (map[string]int64, error) {
	// OFFSET 0: look at the few dirs in question by index, do not read all tracks
	rows, err := r.s.pool.Query(ctx, `
		SELECT f.id, f.name FROM folders f
		WHERE f.parent_id = $1 AND NOT f.is_release AND NOT f.is_disc AND f.files_pending = 0
			AND f.dir_mtime < now() - make_interval(days => $2)
			AND NOT EXISTS (SELECT 1 FROM tracks t WHERE t.folder_id = f.id OFFSET 0)
			AND NOT EXISTS (SELECT 1 FROM folders c WHERE c.parent_id = f.id
				AND (c.files_pending > 0 OR c.dir_mtime >= now() - make_interval(days => $2)
					OR EXISTS (SELECT 1 FROM tracks t WHERE t.folder_id = c.id OFFSET 0)
					OR EXISTS (SELECT 1 FROM folders g WHERE g.parent_id = c.id OFFSET 0)) OFFSET 0)`, parentID, recentDays)
	if err != nil {
		return nil, err
	}
	links := map[string]int64{}
	var id int64
	var name string
	_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error {
		// not a month or label that is still empty: a new release in there must be found
		if info := release.Parse(name); info.Year > 0 && info.Group != "" {
			links[name] = id
		}
		return nil
	})
	return links, err
}

// markSeen marks skipped releases and everything below them (disc dirs, scans, ...) as seen by
// this scan, so the sweep keeps them. The planner cannot know how many releases come in, one or
// thousands, so the query is written to look up each id by index: OFFSET 0 and the array keep it
// from reading the whole table instead.
const markSeenSQL = `
WITH RECURSIVE sub AS (
	SELECT unnest($1::bigint[]) AS id
	UNION ALL
	SELECT c.id FROM sub CROSS JOIN LATERAL (SELECT f.id FROM folders f WHERE f.parent_id = sub.id OFFSET 0) c
)
UPDATE folders SET seen_scan = $2 WHERE id = ANY(ARRAY(SELECT id FROM sub))
RETURNING folders.id`

func (r *run) markSeen(ctx context.Context, t dirTask, releases []int64) error {
	var ids []int64
	err := pgx.BeginFunc(ctx, r.s.pool, func(tx pgx.Tx) error {
		// the planner's guess is far too high: compiling the query would take longer than running it
		if _, err := tx.Exec(ctx, `SET LOCAL jit = off`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, markSeenSQL, releases, r.id)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		return err
	})
	if err == nil && len(t.lib.roots) > 1 {
		r.seen.add(t.root, ids...)
	}
	return err
}

// diffFiles queues new and changed files for tag reading and deletes vanished ones. Files that came
// from another root of a merged library keep their tracks (see roots.go).
func (r *run) diffFiles(ctx context.Context, t dirTask, folderID int64, abs string, audio []fs.DirEntry) (changed bool) {
	s := r.s
	if len(audio) == 0 && len(t.lib.roots) > 1 {
		return false // tracks this root had here: sweepRoots looks for them in the other roots
	}
	known := map[string]knownTrack{}
	elsewhere := map[string]knownTrack{}
	rows, err := s.pool.Query(ctx, `SELECT id, filename, size, mtime, root_idx FROM tracks WHERE folder_id = $1`, folderID)
	if err != nil {
		r.readError(t, err)
		r.pending.unread(folderID)
		return false
	}
	for rows.Next() {
		var k knownTrack
		var name string
		var mt time.Time
		if err := rows.Scan(&k.id, &name, &k.size, &mt, &k.root); err != nil {
			rows.Close()
			r.readError(t, err)
			r.pending.unread(folderID)
			return false
		}
		k.mtime = mt.UnixMicro()
		if k.root == t.root {
			known[name] = k
		} else {
			elsewhere[name] = k
		}
	}
	if err := rows.Err(); err != nil {
		r.readError(t, err)
		r.pending.unread(folderID)
		return false
	}
	// queued work keeps the dir pending until it is in the index (pending.go)
	queue := func() bool {
		if r.pending.mark(folderID) {
			if _, err := s.pool.Exec(ctx, `UPDATE folders SET files_pending = $2 WHERE id = $1`, folderID, pendingScans); err != nil {
				r.readError(t, err)
				r.pending.unread(folderID)
				return false
			}
		}
		r.pending.add(folderID, 1)
		return true
	}

	gone := map[int16]bool{} // other roots: are the files not there any more?
	adopted := map[int16][]int64{}
	for _, e := range audio {
		var info fs.FileInfo
		err := r.io(filepath.Join(abs, e.Name()), func() (err error) { info, err = e.Info(); return })
		name := e.Name()
		if err != nil {
			delete(known, name) // listed but not readable now: not gone
			s.c.errors.Add(1)
			t.lib.readErrs.Add(1)
			r.pending.unread(folderID)
			continue
		}
		s.c.files.Add(1)
		size, mt := info.Size(), info.ModTime().UTC().Truncate(time.Microsecond)
		if k, ok := known[name]; ok {
			delete(known, name)
			if k.size == size && k.mtime == mt.UnixMicro() {
				continue
			}
		} else if k, ok := elsewhere[name]; ok && k.size == size && k.mtime == mt.UnixMicro() {
			if _, checked := gone[k.root]; !checked {
				gone[k.root] = r.goneFrom(t, k.root, name)
			}
			if gone[k.root] {
				adopted[k.root] = append(adopted[k.root], k.id)
				continue
			}
		}
		changed = true
		if !queue() {
			return changed
		}
		select {
		case r.tagJobs <- tagJob{lib: t.lib, folderID: folderID, root: t.root, folderName: t.name, abs: filepath.Join(abs, name), filename: name, size: size, mtime: mt}:
		case <-ctx.Done():
			return changed
		}
	}
	if err := r.adopt(ctx, folderID, t.root, adopted); err != nil {
		r.readError(t, err)
		r.pending.unread(folderID)
	}
	for _, k := range known {
		changed = true
		if !queue() {
			return changed
		}
		select {
		case r.writes <- writeItem{deleteID: k.id, folderID: folderID}:
		case <-ctx.Done():
			return changed
		}
	}
	return changed
}

// updateRelease stores what the directory name, the label folder, a [ZS] label dir or the NFO say.
// A folder that is not a release (any more) keeps its old values here: in a merged library another
// root may hold the audio of the same folder. Finalize clears folders that turned out not to be releases.
func (r *run) updateRelease(ctx context.Context, t dirTask, id int64, abs string, isDisc, hasAudio, hasDiscChild bool, dirLabel, dirGenre, nfo string) error {
	s := r.s
	if !(hasAudio && !isDisc || hasDiscChild) || t.depth == 0 {
		return nil
	}
	info := release.Parse(t.name)
	label := t.label
	if label == nil && dirLabel != "" {
		label = &labelHint{name: dirLabel, source: labelFromTagDir}
	}
	if label == nil && nfo != "" {
		if l := readNFOLabel(filepath.Join(abs, nfo)); l != "" {
			label = &labelHint{name: l, source: labelFromNFO}
		}
	}
	if t.lib.audiobook { // publishers are no labels
		label = nil
	}
	var labelID, labelSource, artistID, artistSource, year any
	relArtist := info.Artist
	if t.lib.artistDirs && t.depth == 1 { // audio right in the artist folder
		t.artist = release.ArtistFolder(t.name)
	}
	if label != nil {
		lookup := s.namedLabelID
		if label.source == labelFromFolder {
			lookup = s.folderLabelID
		}
		lid, err := lookup(ctx, label.name, label.code)
		if err != nil {
			return err
		}
		labelID, labelSource = lid, label.source
	}
	switch {
	case t.artist != "": // artist library: the folder is the artist, the name may say more (feat., vs.)
		aid, err := s.folderArtistID(ctx, t.artist)
		if err != nil {
			return err
		}
		artistID, artistSource = aid, artistFromFolder
		if relArtist == "" {
			relArtist = t.artist
		}
	case info.Artist != "":
		aid, err := s.artistID(ctx, info.Artist)
		if err != nil {
			return err
		}
		artistID = aid
	}
	if info.Year > 0 {
		year = info.Year
	}
	// genre_hint: the genre of a [ZS] / zipscript dir, gone with that dir (in every library; the genre
	// of an audiobook is worked out by the server, see finalize.go and api/metadata.go)
	_, err := s.pool.Exec(ctx, `
		UPDATE folders SET rel_artist = $2, rel_title = $3, catno = $4, rel_source = $5, rel_year = $6, rel_group = $7,
			artist_id = $8, label_id = $9, label_source = $10, genre_hint = $11, artist_source = $12, lang = $13
		WHERE id = $1`,
		id, nullStr(relArtist), nullStr(info.Title), nullStr(info.Cat), nullStr(info.Source), year, nullStr(info.Group),
		artistID, labelID, labelSource, nullStr(dirGenre), artistSource, nullStr(release.Lang(t.name)))
	return err
}

func readNFOLabel(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return ""
	}
	return release.NFOLabel(data)
}

// namedLabelID is labelID for a label named by a [ZS] dir, an NFO or a tag: LABEL_ALIASES can map
// the name to a label folder ("fabric Originals=FABRIC" puts it on Fabric_(FABRIC)).
func (s *Scanner) namedLabelID(ctx context.Context, name, code string) (int64, error) {
	if n, c, ok := s.aliases.Resolve(name, s.labelFolders); ok {
		name, code = n, c
	}
	return s.labelID(ctx, name, code)
}

// folderLabelID is labelID for a label folder Name_(CODE). Two folders whose names only differ
// by a Records/Music suffix (Bondage_(BOND), Bondage_Music_(BONDAGE__BOND)) stay two labels:
// when the name key is taken by a label with another code, the code joins the key.
func (s *Scanner) folderLabelID(ctx context.Context, name, code string) (int64, error) {
	ck := name + "|" + code
	if v, ok := s.folderLabels.Load(ck); ok {
		return v.(int64), nil
	}
	s.folderLabelMu.Lock() // label folders sit side by side and are walked in parallel
	defer s.folderLabelMu.Unlock()
	if v, ok := s.folderLabels.Load(ck); ok {
		return v.(int64), nil
	}
	key := normalize.SameKey(name)
	if code != "" {
		var other *string
		err := s.pool.QueryRow(ctx, `SELECT code FROM labels WHERE name_key = $1`, key).Scan(&other)
		if err == nil && other != nil && !strings.EqualFold(*other, code) {
			key += "#" + strings.ToLower(code)
		}
	}
	id, err := s.labelIDKey(ctx, key, name, code)
	if err == nil {
		s.folderLabels.Store(ck, id)
	}
	return id, err
}

func (s *Scanner) labelID(ctx context.Context, name, code string) (int64, error) {
	return s.labelIDKey(ctx, normalize.SameKey(name), name, code)
}

func (s *Scanner) labelIDKey(ctx context.Context, key, name, code string) (int64, error) {
	if v, ok := s.labels.Load(key); ok {
		return v.(int64), nil
	}
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO labels (name, name_key, sort_name, search_text, code) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (name_key) DO UPDATE SET
			name = CASE WHEN labels.code IS NULL AND EXCLUDED.code IS NOT NULL THEN EXCLUDED.name ELSE labels.name END,
			sort_name = CASE WHEN labels.code IS NULL AND EXCLUDED.code IS NOT NULL THEN EXCLUDED.sort_name ELSE labels.sort_name END,
			search_text = CASE WHEN labels.code IS NULL AND EXCLUDED.code IS NOT NULL THEN EXCLUDED.search_text ELSE labels.search_text END,
			code = COALESCE(labels.code, EXCLUDED.code)
		RETURNING id`,
		name, key, normalize.SortName(name, s.cfg.SortArticles), labelSearch(name, code), nullStr(code)).Scan(&id)
	if err != nil {
		return 0, err
	}
	s.labels.Store(key, id)
	return id, nil
}

func (s *Scanner) artistID(ctx context.Context, name string) (int64, error) {
	key := normalize.SameKey(name)
	if v, ok := s.artists.Load(key); ok {
		return v.(int64), nil
	}
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO artists (name, name_key, sort_name, search_text) VALUES ($1, $2, $3, $4)
		ON CONFLICT (name_key) DO UPDATE SET name = artists.name
		RETURNING id`,
		name, key, normalize.SortName(name, s.cfg.SortArticles), normalize.Fold(name)).Scan(&id)
	if err != nil {
		return 0, err
	}
	s.artists.Store(key, id)
	return id, nil
}

// folderArtistID is artistID for an artist folder: its spelling wins over one taken from a release
// name earlier (Thievery_Corporation over "thievery corporation").
func (s *Scanner) folderArtistID(ctx context.Context, name string) (int64, error) {
	key := normalize.SameKey(name)
	if v, ok := s.folderArtists.Load(key); ok {
		return v.(int64), nil
	}
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO artists (name, name_key, sort_name, search_text) VALUES ($1, $2, $3, $4)
		ON CONFLICT (name_key) DO UPDATE SET name = EXCLUDED.name, sort_name = EXCLUDED.sort_name, search_text = EXCLUDED.search_text
		RETURNING id`,
		name, key, normalize.SortName(name, s.cfg.SortArticles), normalize.Fold(name)).Scan(&id)
	if err != nil {
		return 0, err
	}
	s.folderArtists.Store(key, id)
	s.artists.Store(key, id)
	return id, nil
}

func (r *run) readError(t dirTask, err error) {
	if errors.Is(err, context.Canceled) {
		return // the scan is being stopped: folders cut short are no read errors
	}
	r.s.c.errors.Add(1)
	t.lib.readErrs.Add(1)
	r.pending.unread(t.parentID)
	r.problem(path.Join(t.lib.name, t.rel), err)
	slog.Warn("scan error", "library", t.lib.name, "path", t.rel, "err", err)
}

func labelSearch(name, code string) string {
	return strings.TrimSpace(normalize.Fold(name) + " " + normalize.Fold(code))
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
