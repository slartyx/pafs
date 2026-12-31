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
		RETURNING id, (SELECT dir_mtime FROM old), files_pending`,
		t.lib.id, t.rel, parent, t.name, normalize.Natural(t.name), normalize.Fold(t.name), t.depth, mtime, r.id, isDisc, pendingScans,
	).Scan(&id, &oldMtime, &pending)
	if err != nil {
		r.readError(t, err)
		return nil
	}

	r.pending.start(id, pending)
	defer func() {
		if ctx.Err() == nil { // stopped: the dir stays pending
			r.pending.done(id)
		}
	}()

	unchanged := r.mode == Quick && oldMtime != nil && oldMtime.Equal(mtime) && pending == 0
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
	// quick scan: a release that is already indexed is not opened again (releases do not change
	// once they are complete). Only its dir date from this listing is compared, so a release that
	// was still being copied during the last scan is read once more.
	var known map[string]time.Time
	var skipped []string
	if r.mode == Quick && len(subdirs) > 0 {
		if known, err = r.knownReleases(ctx, id); err != nil {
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
		if mt, ok := known[e.Name()]; ok {
			// the dir date comes from a stat of the dir itself: the date in a listing is stale on NTFS
			// (it only follows changes inside the dir much later), so it would hide new and removed files.
			// One stat instead of a listing and a stat per file; on error the dir is read as usual.
			child := filepath.Join(abs, e.Name())
			var info fs.FileInfo
			if err := r.io(child, func() (e2 error) { info, e2 = os.Stat(child); return }); err == nil &&
				info.ModTime().UTC().Truncate(time.Microsecond).Equal(mt) {
				skipped = append(skipped, path.Join(t.rel, e.Name()))
				continue
			}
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
		if err := r.markSeen(ctx, t.lib.id, skipped); err != nil {
			// not marked: they would be swept, so the read error keeps the sweep off for this library
			r.readError(t, err)
			return children
		}
		s.c.skipped.Add(int64(len(skipped)))
	}
	return children
}

// knownReleases: the releases below folder parentID in the index, by dir name, with their dir date.
// Not the ones an earlier scan did not finish (files_pending, of the dir or one below it like CD2).
func (r *run) knownReleases(ctx context.Context, parentID int64) (map[string]time.Time, error) {
	rows, err := r.s.pool.Query(ctx, `
		SELECT f.name, f.dir_mtime FROM folders f WHERE f.parent_id = $1 AND f.is_release AND f.files_pending = 0
			AND NOT EXISTS (SELECT 1 FROM folders c WHERE c.library_id = f.library_id AND c.files_pending > 0
				AND c.path >= (f.path || '/') COLLATE "C" AND c.path < (f.path || '0') COLLATE "C")`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := map[string]time.Time{}
	for rows.Next() {
		var name string
		var mt time.Time
		if err := rows.Scan(&name, &mt); err != nil {
			return nil, err
		}
		known[name] = mt.UTC()
	}
	return known, rows.Err()
}

// markSeen marks skipped releases and everything below them (disc dirs, scans, ...) as seen by
// this scan, so the sweep keeps them. The subtree is a range of the byte-sorted path:
// "p/" <= path < "p0" ('0' follows '/').
const markSeenSQL = `
UPDATE folders f SET seen_scan = $3
FROM unnest($2::text[]) AS p(path)
WHERE f.library_id = $1 AND f.seen_scan <> $3
	AND (f.path = p.path COLLATE "C" OR (f.path >= (p.path || '/') COLLATE "C" AND f.path < (p.path || '0') COLLATE "C"))`

func (r *run) markSeen(ctx context.Context, libID int, paths []string) error {
	_, err := r.s.pool.Exec(ctx, markSeenSQL, libID, paths, r.id)
	return err
}

// diffFiles queues new and changed files for tag reading and deletes vanished ones.
func (r *run) diffFiles(ctx context.Context, t dirTask, folderID int64, abs string, audio []fs.DirEntry) (changed bool) {
	s := r.s
	known := map[string]knownTrack{}
	rows, err := s.pool.Query(ctx, `SELECT id, filename, size, mtime FROM tracks WHERE folder_id = $1 AND root_idx = $2`, folderID, t.root)
	if err != nil {
		r.readError(t, err)
		r.pending.unread(folderID)
		return false
	}
	for rows.Next() {
		var k knownTrack
		var name string
		var mt time.Time
		if err := rows.Scan(&k.id, &name, &k.size, &mt); err != nil {
			rows.Close()
			r.readError(t, err)
			r.pending.unread(folderID)
			return false
		}
		k.mtime = mt.UnixMicro()
		known[name] = k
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
