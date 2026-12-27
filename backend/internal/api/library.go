package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/normalize"
)

// Folder is one row of the commander view: a directory, usually a release.
type Folder struct {
	ID          int64     `json:"id"`
	LibraryID   int       `json:"libraryId"`
	Library     string    `json:"library"`
	ParentID    *int64    `json:"parentId"`
	Path        string    `json:"path"`
	Name        string    `json:"name"`
	Mtime       time.Time `json:"mtime"`
	AddedAt     time.Time `json:"addedAt"`
	Children    int       `json:"children"`
	Dirs        int       `json:"dirs"`
	Tracks      int       `json:"tracks"`
	IsRelease   bool      `json:"isRelease"`
	IsDisc      bool      `json:"isDisc"`
	RelTracks   int       `json:"relTracks"`
	DurationMs  int64     `json:"durationMs"`
	Size        int64     `json:"size"`
	Formats     int16     `json:"formats"`
	Bitrate     *int32    `json:"bitrate"`
	SampleRate  *int32    `json:"sampleRate"`
	BitDepth    *int16    `json:"bitDepth"`
	Artist      *string   `json:"artist"`
	Title       *string   `json:"title"`
	Catno       *string   `json:"catno"`
	Source      *string   `json:"source"`
	Year        *int16    `json:"year"`
	Group       *string   `json:"group"`
	Genre       *string   `json:"genre"`
	ArtistID    *int64    `json:"artistId"`
	LabelID     *int64    `json:"labelId"`
	Label       *string   `json:"label"`
	Plays       *int64    `json:"plays,omitempty"`       // most played releases
	Series      string    `json:"series,omitempty"`      // audiobook series or author
	SeriesKey   string    `json:"seriesKey,omitempty"`   // audiobook series or author key
	Episode     int       `json:"episode,omitempty"`     // audiobook episode number (> 0)
	LibraryKind string    `json:"libraryKind,omitempty"` // "music" or "audiobook" on detail view
	// Cover: "known" (looked up, in the cache), "try" (not looked up yet or only tried locally: asking
	// finds it or says no) or "none" (no cover anywhere, or not a release).
	Cover string `json:"cover"`

	sortName string
	epSort   int64
	favAt    time.Time
}

const folderCols = `f.id, f.library_id, lb.name, f.parent_id, f.path, f.name, f.dir_mtime, f.added_at, f.child_count,
	f.dir_count, f.track_count, f.is_release, f.is_disc, f.rel_tracks, f.rel_duration_ms, f.rel_size, f.formats, f.bitrate_kbps,
	f.sample_rate, f.bit_depth, f.rel_artist, f.rel_title, f.catno, f.rel_source, f.rel_year, f.rel_group, f.genre,
	f.artist_id, coalesce(f.label_id, CASE WHEN lb.label_dirs AND f.depth = 1 THEN ` + labelDirLabel + ` END), l.name, f.sort_name,
	CASE WHEN f.is_release THEN CASE WHEN f.cover IS NULL OR f.cover = '' THEN 'try' WHEN f.cover = 'none' THEN 'none' ELSE 'known' END
		WHEN lb.label_dirs AND f.depth = 1 THEN coalesce((SELECT CASE WHEN li.logo <> '' THEN 'known' WHEN li.ok THEN 'none' ELSE 'try' END
			FROM label_info li WHERE li.label_id = ` + labelDirLabel + `), 'try')
		ELSE 'none' END`

const folderFrom = ` FROM folders f JOIN libraries lb ON lb.id = f.library_id LEFT JOIN labels l ON l.id = f.label_id `

func scanFolder(row pgx.CollectableRow) (Folder, error) {
	var f Folder
	err := row.Scan(&f.ID, &f.LibraryID, &f.Library, &f.ParentID, &f.Path, &f.Name, &f.Mtime, &f.AddedAt, &f.Children,
		&f.Dirs, &f.Tracks, &f.IsRelease, &f.IsDisc, &f.RelTracks, &f.DurationMs, &f.Size, &f.Formats, &f.Bitrate,
		&f.SampleRate, &f.BitDepth, &f.Artist, &f.Title, &f.Catno, &f.Source, &f.Year, &f.Group, &f.Genre,
		&f.ArtistID, &f.LabelID, &f.Label, &f.sortName, &f.Cover)
	return f, err
}

func scanFavFolder(row pgx.CollectableRow) (Folder, error) {
	var f Folder
	err := row.Scan(&f.ID, &f.LibraryID, &f.Library, &f.ParentID, &f.Path, &f.Name, &f.Mtime, &f.AddedAt, &f.Children,
		&f.Dirs, &f.Tracks, &f.IsRelease, &f.IsDisc, &f.RelTracks, &f.DurationMs, &f.Size, &f.Formats, &f.Bitrate,
		&f.SampleRate, &f.BitDepth, &f.Artist, &f.Title, &f.Catno, &f.Source, &f.Year, &f.Group, &f.Genre,
		&f.ArtistID, &f.LabelID, &f.Label, &f.sortName, &f.Cover, &f.favAt)
	return f, err
}

// musicOnly keeps the releases (or folders) f of audiobook libraries out of the music views.
const musicOnly = `f.library_id IN (SELECT id FROM libraries WHERE kind = 'music')`

// audiobookOnly is its counterpart for the audiobooks view.
const audiobookOnly = `f.library_id IN (SELECT id FROM libraries WHERE kind = 'audiobook')`

// Track is one audio file.
type Track struct {
	ID          int64      `json:"id"`
	FolderID    int64      `json:"folderId"`
	LibraryID   int        `json:"libraryId"`
	ReleaseID   int64      `json:"releaseId"`
	Release     string     `json:"release"`
	Filename    string     `json:"filename"`
	Title       string     `json:"title"`
	Artist      *string    `json:"artist"`
	Album       *string    `json:"album"`
	AlbumArtist *string    `json:"albumArtist"`
	ArtistID    *int64     `json:"artistId,omitempty"` // the release's artist (artists index), nil when it has none
	Genre       *string    `json:"genre"`
	Label       *string    `json:"label"`
	Year        *int16     `json:"year"`
	TrackNo     *int16     `json:"trackNo"`
	DiscNo      *int16     `json:"discNo"`
	DurationMs  *int32     `json:"durationMs"`
	Bitrate     *int32     `json:"bitrate"`
	SampleRate  *int32     `json:"sampleRate"`
	BitDepth    *int16     `json:"bitDepth"`
	Format      string     `json:"format"`
	Size        int64      `json:"size"`
	Date        time.Time  `json:"date"`               // date of the release dir
	Score       *float64   `json:"score,omitempty"`    // AI search: similarity 0..1
	PlayedAt    *time.Time `json:"playedAt,omitempty"` // listening history
	Plays       *int64     `json:"plays,omitempty"`    // most played
	UserID      *int64     `json:"userId,omitempty"`   // listening history: who played it
	UserName    *string    `json:"userName,omitempty"` // listening history: username

	sortKey, fileSort, path string
	root                    int16
	favAt                   time.Time
	pos                     int64 // position in a playlist
}

// trackCols: genre is the track's tag, else the release's; label is the release's (label dir, NFO,
// [ZS], aliases), else the track's tag. The disc folder f has its release in p.
const trackCols = `t.id, t.folder_id, coalesce(p.id, f.id), coalesce(p.name, f.name), t.filename, t.title, t.artist,
	t.album, t.album_artist, coalesce(t.genre, p.genre, f.genre),
	coalesce((SELECT l.name FROM labels l WHERE l.id = coalesce(p.label_id, f.label_id)), t.label), t.year, t.track_no, t.disc_no, t.duration_ms, t.bitrate_kbps,
	t.sample_rate, t.bit_depth, CASE t.format WHEN 2 THEN 'flac' ELSE 'mp3' END, t.size, coalesce(p.dir_mtime, f.dir_mtime), t.sort_key, t.file_sort,
	f.path, t.root_idx, f.library_id, coalesce(p.artist_id, f.artist_id)`

const trackFrom = ` FROM tracks t JOIN folders f ON f.id = t.folder_id LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id `

func trackDest(t *Track) []any {
	return []any{&t.ID, &t.FolderID, &t.ReleaseID, &t.Release, &t.Filename, &t.Title, &t.Artist, &t.Album,
		&t.AlbumArtist, &t.Genre, &t.Label, &t.Year, &t.TrackNo, &t.DiscNo, &t.DurationMs, &t.Bitrate, &t.SampleRate,
		&t.BitDepth, &t.Format, &t.Size, &t.Date, &t.sortKey, &t.fileSort, &t.path, &t.root, &t.LibraryID, &t.ArtistID}
}

func scanTrack(row pgx.CollectableRow) (Track, error) {
	var t Track
	err := row.Scan(trackDest(&t)...)
	return t, err
}

func scanFavTrack(row pgx.CollectableRow) (Track, error) {
	var t Track
	err := row.Scan(append(trackDest(&t), &t.favAt)...)
	return t, err
}

func (s *Server) queryFolders(ctx context.Context, sql string, args ...any) ([]Folder, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+folderCols+folderFrom+sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanFolder)
}

func (s *Server) queryTracks(ctx context.Context, sql string, args ...any) ([]Track, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+trackCols+trackFrom+sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanTrack)
}

func byName(f Folder) cursor  { return cursor{K: f.sortName, I: f.ID} }
func byMtime(f Folder) cursor { return cursor{T: f.Mtime, I: f.ID} }
func byAdded(f Folder) cursor { return cursor{T: f.AddedAt, I: f.ID} }

// ---------- handlers ----------

type Stats struct {
	Releases   int64 `json:"releases"`
	Tracks     int64 `json:"tracks"`
	DurationMs int64 `json:"durationMs"`
	Size       int64 `json:"size"`
	Labels     int64 `json:"labels"`
	Artists    int64 `json:"artists"`
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	var st Stats
	err := s.pool.QueryRow(r.Context(), `
		SELECT count(*), coalesce(sum(rel_tracks), 0), coalesce(sum(rel_duration_ms), 0), coalesce(sum(rel_size), 0),
			(SELECT count(*) FROM labels WHERE release_count > 0), (SELECT count(*) FROM artists WHERE release_count > 0)
		FROM folders f WHERE f.is_release AND `+musicOnly).Scan(&st.Releases, &st.Tracks, &st.DurationMs, &st.Size, &st.Labels, &st.Artists)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, st)
}

type Library struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	LabelDirs    bool   `json:"labelDirs"`
	Kind         string `json:"kind"` // "music" or "audiobook"
	RootFolderID *int64 `json:"rootFolderId"`
	Children     int    `json:"children"`
	Dirs         int    `json:"dirs"`
	Releases     int64  `json:"releases"`
}

func (s *Server) libraries(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `
		SELECT l.id, l.name, l.label_dirs, l.kind, f.id, coalesce(f.child_count, 0), coalesce(f.dir_count, 0),
			(SELECT count(*) FROM folders x WHERE x.library_id = l.id AND x.is_release)
		FROM libraries l LEFT JOIN folders f ON f.library_id = l.id AND f.parent_id IS NULL
		WHERE l.enabled ORDER BY l.position`)
	if err != nil {
		serverError(w, r, err)
		return
	}
	libs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Library, error) {
		var l Library
		err := row.Scan(&l.ID, &l.Name, &l.LabelDirs, &l.Kind, &l.RootFolderID, &l.Children, &l.Dirs, &l.Releases)
		return l, err
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, libs)
}

type Crumb struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type FolderDetail struct {
	Folder
	Crumbs []Crumb `json:"crumbs"`
	// releases anywhere below this folder (header of library, label, year, month folders)
	ChildReleases   int64 `json:"childReleases"`
	ChildDurationMs int64 `json:"childDurationMs"`
}

func (s *Server) folder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	fs, err := s.queryFolders(r.Context(), `WHERE f.id = $1`, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if len(fs) == 0 {
		fail(w, 404, "folder not found")
		return
	}
	rows, err := s.pool.Query(r.Context(), `
		WITH RECURSIVE up AS (
			SELECT id, parent_id, name, 0 AS lvl FROM folders WHERE id = $1
			UNION ALL
			SELECT f.id, f.parent_id, f.name, up.lvl + 1 FROM folders f JOIN up ON f.id = up.parent_id
		) SELECT id, name FROM up ORDER BY lvl DESC`, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	crumbs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Crumb, error) {
		var c Crumb
		err := row.Scan(&c.ID, &c.Name)
		return c, err
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	d := FolderDetail{Folder: fs[0], Crumbs: crumbs}
	if kind := s.libraryKind(r.Context(), d.LibraryID); kind != "" {
		d.LibraryKind = kind
		if kind == "audiobook" && d.IsRelease {
			var artist, title string
			if d.Artist != nil {
				artist = *d.Artist
			}
			if d.Title != nil {
				title = *d.Title
			}
			disp, key := bookSeries(d.Name, artist, title)
			if !isGenericSeriesKey(key) {
				d.Series = strings.ToLower(disp)
				d.SeriesKey = key
			}
			d.Episode = episodeNum(d.Name, title)
			if d.Genre != nil { // a placeholder tag ("Speech") is no genre; this request writes nothing
				if g := displayGenre(*d.Genre); g != "" {
					d.Genre = &g
				} else {
					d.Genre = nil
				}
			}
		}
	}
	if d.Children > 0 && !d.IsRelease {
		// all releases below this folder (library root, label, year or month folder)
		where, args := `WHERE library_id = $1 AND is_release`, []any{d.LibraryID}
		if d.Path != "" {
			where += ` AND path LIKE $2`
			args = append(args, normalize.EscapeLike(d.Path)+"/%")
		}
		if err := s.pool.QueryRow(r.Context(), `SELECT count(*), coalesce(sum(rel_duration_ms), 0) FROM folders `+where, args...).
			Scan(&d.ChildReleases, &d.ChildDurationMs); err != nil {
			serverError(w, r, err)
			return
		}
	}
	writeJSON(w, 200, d)
}

func (s *Server) folderChildren(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	c, has, err := readCursor(r)
	if !ok || err != nil {
		fail(w, 400, "bad request")
		return
	}
	q := r.URL.Query()
	n := limit(r, 200, 1000)
	where := `WHERE f.parent_id = $1 AND f.has_audio `
	args := []any{id}
	if q.Get("dirs") == "1" { // folder tree: no releases, only folders that group them
		where += `AND NOT f.is_release AND NOT f.is_disc `
	}
	if g := q.Get("genre"); g != "" { // genre chips above the list
		args = append(args, g)
		where += fmt.Sprintf(`AND f.is_release AND f.genre = $%d `, len(args))
	}
	p, err := s.folderPage(r.Context(), "", strings.TrimPrefix(where, "WHERE "), args, listSort(r, "name", "date"), c, has, n)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !has {
		var total int64
		if err := s.pool.QueryRow(r.Context(), `SELECT count(*) FROM folders f `+where, args...).Scan(&total); err == nil {
			p.Total = &total
		}
	}
	writeJSON(w, 200, p)
}

// TreeResult is a filtered folder tree: the matching folders plus their ancestors.
type TreeResult struct {
	Items   []Folder `json:"items"`
	Matches []int64  `json:"matches"`
	More    bool     `json:"more"` // more than maxTreeMatches folders match
}

const maxTreeMatches = 500

// folderTree filters the sidebar tree (folders that group releases) by name. The ancestors of
// every match come along so the client can draw the matches in place.
func (s *Server) folderTree(w http.ResponseWriter, r *http.Request) {
	res := TreeResult{Items: []Folder{}, Matches: []int64{}}
	cond, args := contains("search_text", r.URL.Query().Get("q"), 1)
	if cond == "" {
		writeJSON(w, 200, res)
		return
	}
	args = append(args, maxTreeMatches+1)
	rows, err := s.pool.Query(r.Context(), fmt.Sprintf(`SELECT id FROM folders
		WHERE has_audio AND NOT is_release AND NOT is_disc AND parent_id IS NOT NULL AND %s
		ORDER BY sort_name, id LIMIT $%d`, cond, len(args)), args...)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if res.Matches, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
		serverError(w, r, err)
		return
	}
	if len(res.Matches) > maxTreeMatches {
		res.Matches, res.More = res.Matches[:maxTreeMatches], true
	}
	if len(res.Matches) == 0 {
		writeJSON(w, 200, res)
		return
	}
	items, err := s.queryFolders(r.Context(), `WHERE f.id IN (
		WITH RECURSIVE up AS (
			SELECT id, parent_id FROM folders WHERE id = ANY($1)
			UNION SELECT p.id, p.parent_id FROM folders p JOIN up ON p.id = up.parent_id
		) SELECT id FROM up) ORDER BY f.sort_name, f.id`, res.Matches)
	if err != nil {
		serverError(w, r, err)
		return
	}
	res.Items = items
	writeJSON(w, 200, res)
}

// Count is a name with a number of releases (genres, A-Z index).
type Count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func (s *Server) counts(w http.ResponseWriter, r *http.Request, sql string, args ...any) {
	rows, err := s.pool.Query(r.Context(), sql, args...)
	if err != nil {
		serverError(w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Count, error) {
		var c Count
		err := row.Scan(&c.Name, &c.Count)
		return c, err
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	if items == nil {
		items = []Count{}
	}
	writeJSON(w, 200, items)
}

// folderGenres: genres of the releases directly in a folder, for the filter chips.
func (s *Server) folderGenres(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	s.counts(w, r, `SELECT genre, count(*) FROM folders WHERE parent_id = $1 AND is_release AND genre IS NOT NULL
		GROUP BY genre ORDER BY count(*) DESC, genre LIMIT 50`, id)
}

// folderIndex: how many subfolders start with each letter ("#" for digits and the rest), in list
// order, so the A-Z bar can jump to a position.
func (s *Server) folderIndex(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	where, args := `WHERE parent_id = $1 AND has_audio`, []any{id}
	if g := r.URL.Query().Get("genre"); g != "" {
		where += ` AND is_release AND genre = $2`
		args = append(args, g)
	}
	s.counts(w, r, `SELECT CASE WHEN substr(sort_name, 1, 1) BETWEEN 'a' AND 'z' THEN upper(substr(sort_name, 1, 1)) ELSE '#' END,
		count(*) FROM folders `+where+` GROUP BY 1 ORDER BY min(sort_name)`, args...)
}

// genres: the genres of the music releases.
func (s *Server) genres(w http.ResponseWriter, r *http.Request) {
	s.counts(w, r, `SELECT f.genre, count(*) FROM folders f WHERE f.is_release AND f.genre IS NOT NULL AND `+musicOnly+`
		GROUP BY f.genre ORDER BY count(*) DESC, f.genre`)
}

func (s *Server) genreReleases(w http.ResponseWriter, r *http.Request) {
	g := r.URL.Query().Get("name")
	c, has, err := readCursor(r)
	if g == "" || err != nil {
		fail(w, 400, "bad request")
		return
	}
	p, err := s.folderPage(r.Context(), "", "f.is_release AND f.genre = $1 AND "+musicOnly, []any{g}, listSort(r, "name", "date"), c, has, limit(r, 200, 1000))
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !has {
		var total int64
		if s.pool.QueryRow(r.Context(), `SELECT count(*) FROM folders f WHERE f.is_release AND f.genre = $1 AND `+musicOnly, g).Scan(&total) == nil {
			p.Total = &total
		}
	}
	writeJSON(w, 200, p)
}

// folderTracks lists the tracks of a folder; a release also gets the tracks of its disc folders.
func (s *Server) folderTracks(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	c, has, err := readCursor(r)
	if !ok || err != nil {
		fail(w, 400, "bad request")
		return
	}
	n := limit(r, 500, 2000)
	const where = `WHERE (f.id = $1 OR (f.parent_id = $1 AND f.is_disc)) `
	var items []Track
	if has {
		items, err = s.queryTracks(r.Context(), where+`AND (f.path, t.root_idx, t.file_sort, t.id) > ($2, $3, $4, $5)
			ORDER BY f.path, t.root_idx, t.file_sort, t.id LIMIT $6`, id, c.K, c.N, c.K2, c.I, n+1)
	} else {
		items, err = s.queryTracks(r.Context(), where+`ORDER BY f.path, t.root_idx, t.file_sort, t.id LIMIT $2`, id, n+1)
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	p := page(items, n, func(t Track) cursor { return cursor{K: t.path, N: t.root, K2: t.fileSort, I: t.ID} })
	if !has {
		var total int64
		if err := s.pool.QueryRow(r.Context(), `SELECT CASE WHEN is_release THEN rel_tracks ELSE track_count END FROM folders WHERE id = $1`, id).Scan(&total); err == nil {
			p.Total = &total
		}
	}
	writeJSON(w, 200, p)
}

// folderAllTracks returns every track below a folder in path order (for "play folder" on a
// label or month folder), capped by ?limit (default 2000, max 10000). ?genre keeps only the
// releases directly in the folder with that genre, like the children list.
func (s *Server) folderAllTracks(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	var lib int
	var path string
	err := s.pool.QueryRow(r.Context(), `SELECT library_id, path FROM folders WHERE id = $1`, id).Scan(&lib, &path)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "folder not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	where := `WHERE f.library_id = $1 `
	args := []any{lib}
	if path != "" {
		args = append(args, path, normalize.EscapeLike(path)+"/%")
		where += `AND (f.path = $2 OR f.path LIKE $3) `
	}
	if g := r.URL.Query().Get("genre"); g != "" { // the genre chip shown above the list: only those releases
		args = append(args, id, g)
		x, y := len(args)-1, len(args)
		where += fmt.Sprintf(`AND CASE WHEN p.id IS NULL THEN f.parent_id = $%[1]d AND f.is_release AND f.genre = $%[2]d
			ELSE p.parent_id = $%[1]d AND p.is_release AND p.genre = $%[2]d END `, x, y)
	}
	args = append(args, limit(r, 2000, 10000))
	items, err := s.queryTracks(r.Context(), where+fmt.Sprintf(`ORDER BY f.path, t.root_idx, t.file_sort, t.id LIMIT $%d`, len(args)), args...)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if items == nil {
		items = []Track{}
	}
	writeJSON(w, 200, items)
}

func (s *Server) releases(w http.ResponseWriter, r *http.Request) {
	c, has, err := readCursor(r)
	if err != nil {
		fail(w, 400, "bad cursor")
		return
	}
	p, err := s.folderPage(r.Context(), "", "f.is_release AND "+musicOnly, nil, listSort(r, "name", "date", "added"), c, has, limit(r, 200, 1000))
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !has {
		var total int64
		if err := s.pool.QueryRow(r.Context(), `SELECT count(*) FROM folders f WHERE f.is_release AND `+musicOnly).Scan(&total); err == nil {
			p.Total = &total
		}
	}
	writeJSON(w, 200, p)
}

// Entity is an artist or a label.
type Entity struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Code     *string   `json:"code,omitempty"`
	Releases int       `json:"releases"`
	Latest   time.Time `json:"latest"` // dir date of the newest release

	sortName string
	favAt    time.Time
}

func (s *Server) entities(w http.ResponseWriter, r *http.Request, table string) {
	c, has, err := readCursor(r)
	if err != nil {
		fail(w, 400, "bad cursor")
		return
	}
	n := limit(r, 200, 1000)
	code := "NULL::text"
	if table == "labels" {
		code = "code"
	}
	where := `WHERE release_count > 0 `
	var args []any
	if cond, a := contains("search_text", r.URL.Query().Get("q"), 1); cond != "" { // sidebar quick filter
		where += `AND ` + cond + ` `
		args = a
	}
	countArgs := args
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	sql := `SELECT id, name, ` + code + `, release_count, latest_at, sort_name FROM ` + table + ` ` + where
	key := func(e Entity) cursor { return cursor{K: e.sortName, I: e.ID} }
	if listSort(r, "name", "date") == "date" { // newest release first
		key = func(e Entity) cursor { return cursor{T: e.Latest, I: e.ID} }
		if has {
			sql += `AND (latest_at, id) < (` + arg(c.T) + `, ` + arg(c.I) + `) `
		}
		sql += `ORDER BY latest_at DESC, id DESC LIMIT ` + arg(n+1)
	} else {
		if has {
			sql += `AND (sort_name, id) > (` + arg(c.K) + `, ` + arg(c.I) + `) `
		}
		sql += `ORDER BY sort_name, id LIMIT ` + arg(n+1)
	}
	rows, err := s.pool.Query(r.Context(), sql, args...)
	if err != nil {
		serverError(w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, scanEntity)
	if err != nil {
		serverError(w, r, err)
		return
	}
	p := page(items, n, key)
	if !has {
		var total int64
		if err := s.pool.QueryRow(r.Context(), `SELECT count(*) FROM `+table+` `+where, countArgs...).Scan(&total); err == nil {
			p.Total = &total
		}
	}
	writeJSON(w, 200, p)
}

func scanEntity(row pgx.CollectableRow) (Entity, error) {
	var e Entity
	err := row.Scan(&e.ID, &e.Name, &e.Code, &e.Releases, &e.Latest, &e.sortName)
	return e, err
}

func (s *Server) entity(w http.ResponseWriter, r *http.Request, table string) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	code := "NULL::text"
	if table == "labels" {
		code = "code"
	}
	rows, err := s.pool.Query(r.Context(), `SELECT id, name, `+code+`, release_count, latest_at, sort_name FROM `+table+` WHERE id = $1`, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	e, err := pgx.CollectExactlyOneRow(rows, scanEntity)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, e)
}

func (s *Server) entityReleases(w http.ResponseWriter, r *http.Request, col string) {
	id, ok := pathID(r)
	c, has, err := readCursor(r)
	if !ok || err != nil {
		fail(w, 400, "bad request")
		return
	}
	p, err := s.folderPage(r.Context(), "", "f.is_release AND f."+col+" = $1 AND "+musicOnly, []any{id}, listSort(r, "name", "date"), c, has, limit(r, 200, 1000))
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !has {
		var total int64
		if err := s.pool.QueryRow(r.Context(), `SELECT count(*) FROM folders f WHERE f.is_release AND f.`+col+` = $1 AND `+musicOnly, id).Scan(&total); err == nil {
			p.Total = &total
		}
	}
	writeJSON(w, 200, p)
}

func (s *Server) artists(w http.ResponseWriter, r *http.Request) { s.entities(w, r, "artists") }
func (s *Server) labels(w http.ResponseWriter, r *http.Request)  { s.entities(w, r, "labels") }
func (s *Server) artist(w http.ResponseWriter, r *http.Request)  { s.entity(w, r, "artists") }
func (s *Server) label(w http.ResponseWriter, r *http.Request)   { s.entity(w, r, "labels") }
func (s *Server) artistReleases(w http.ResponseWriter, r *http.Request) {
	s.entityReleases(w, r, "artist_id")
}
func (s *Server) labelReleases(w http.ResponseWriter, r *http.Request) {
	s.entityReleases(w, r, "label_id")
}

// findArtist: the artist of a track for the player (?name= the track's artist tag, ?release= its
// release): the artist with that name and releases, else the release's artist.
func (s *Server) findArtist(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rel, _ := strconv.ParseInt(q.Get("release"), 10, 64)
	var id *int64
	err := s.pool.QueryRow(r.Context(), `SELECT coalesce(
		(SELECT id FROM artists WHERE name_key = $1 AND release_count > 0),
		(SELECT a.id FROM folders f JOIN artists a ON a.id = f.artist_id WHERE f.id = $2 AND f.is_release AND a.release_count > 0))`, normalize.SameKey(q.Get("name")), rel).Scan(&id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if id == nil {
		fail(w, 404, "artist not found")
		return
	}
	writeJSON(w, 200, map[string]int64{"id": *id})
}

func (s *Server) track(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	items, err := s.queryTracks(r.Context(), `WHERE t.id = $1`, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if len(items) == 0 {
		fail(w, 404, "track not found")
		return
	}
	writeJSON(w, 200, items[0])
}

// tracksBatch returns tracks in the requested order (restoring a saved queue). Missing ids are skipped.
func (s *Server) tracksBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) > 10000 {
		fail(w, 400, "expected {ids: [...]} with at most 10000 ids")
		return
	}
	items, err := s.queryTracks(r.Context(), `JOIN unnest($1::bigint[]) WITH ORDINALITY AS q(id, ord) ON q.id = t.id ORDER BY q.ord`, req.IDs)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if items == nil {
		items = []Track{}
	}
	writeJSON(w, 200, items)
}
