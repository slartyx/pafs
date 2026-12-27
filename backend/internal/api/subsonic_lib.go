package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/db"
)

// Subsonic step 2: the tag based views. An album is a release dir (id d<folder>, as in the dir
// view), an artist is a release artist (a<artist id>, its picture is the cover of its newest
// release); favorites are the pafs favorites (dirs, tracks, artists), playlists the pafs playlists (p<id>; smart ones are drawn
// anew on every load and cannot be changed from an app). Lists the apps page with offset/size
// (the spec has no cursor); the full sync (search3 with an empty query) pages the tracks by id.

const ssMaxPage = 1000 // largest page an app gets at once

// ssMaxArtistPage: artists are small rows, and some apps (NaviBeat) list them with search3 in pages of
// 5000 per library and take a shorter page as the end.
const ssMaxArtistPage = 10000

type ssAlbum struct {
	ID        string    `xml:"id,attr" json:"id"`
	Name      string    `xml:"name,attr" json:"name"`
	Artist    string    `xml:"artist,attr,omitempty" json:"artist,omitempty"`
	ArtistID  string    `xml:"artistId,attr,omitempty" json:"artistId,omitempty"`
	CoverArt  string    `xml:"coverArt,attr,omitempty" json:"coverArt,omitempty"`
	SongCount int       `xml:"songCount,attr" json:"songCount"`
	Duration  int       `xml:"duration,attr" json:"duration"`
	Created   string    `xml:"created,attr" json:"created"`
	Year      int       `xml:"year,attr,omitempty" json:"year,omitempty"`
	Genre     string    `xml:"genre,attr,omitempty" json:"genre,omitempty"`
	Starred   string    `xml:"starred,attr,omitempty" json:"starred,omitempty"`
	Song      []ssChild `xml:"song" json:"song,omitempty"`
}

type ssArtist struct {
	ID         string `xml:"id,attr" json:"id"`
	Name       string `xml:"name,attr" json:"name"`
	CoverArt   string `xml:"coverArt,attr,omitempty" json:"coverArt,omitempty"`
	AlbumCount int    `xml:"albumCount,attr" json:"albumCount"`
	Starred    string `xml:"starred,attr,omitempty" json:"starred,omitempty"`
	// OpenSubsonic, always there as Navidrome has them (an app may expect them)
	SortName string `xml:"sortName,attr" json:"sortName"`
	// an absolute url of the artist's cover, set for every answer in ssWrite (ssArtistImages)
	ArtistImageURL string    `xml:"artistImageUrl,attr,omitempty" json:"artistImageUrl,omitempty"`
	MusicBrainzID  string    `xml:"musicBrainzId,attr" json:"musicBrainzId"`
	Roles          []string  `xml:"roles" json:"roles"`
	Album          []ssAlbum `xml:"album" json:"album,omitempty"`
}

// ssArtistMin: setting SUBSONIC_ARTISTS_MIN_RELEASES, at least 1.
func (s *Server) ssArtistMin() int { return max(s.cfg.SubsonicArtistMin, 1) }

// ssArtistRoles: the artists of pafs are the artists of releases.
var ssArtistRoles = []string{"albumartist", "artist"}

type ssArtistsID3 struct {
	IgnoredArticles string          `xml:"ignoredArticles,attr" json:"ignoredArticles"`
	Index           []ssArtistIndex `xml:"index" json:"index"`
}

type ssArtistIndex struct {
	Name   string     `xml:"name,attr" json:"name"`
	Artist []ssArtist `xml:"artist" json:"artist"`
}

type ssAlbumList2 struct {
	Album []ssAlbum `xml:"album" json:"album"`
}

type ssAlbumList struct {
	Album []ssChild `xml:"album" json:"album"`
}

type ssStarred2 struct {
	Artist []ssArtist `xml:"artist" json:"artist"`
	Album  []ssAlbum  `xml:"album" json:"album"`
	Song   []ssChild  `xml:"song" json:"song"`
}

type ssStarred struct {
	Artist []ssIndexItem `xml:"artist" json:"artist"`
	Album  []ssChild     `xml:"album" json:"album"`
	Song   []ssChild     `xml:"song" json:"song"`
}

type ssSearch3 struct {
	Artist []ssArtist `xml:"artist" json:"artist"`
	Album  []ssAlbum  `xml:"album" json:"album"`
	Song   []ssChild  `xml:"song" json:"song"`
}

type ssSearch2 struct {
	Artist []ssIndexItem `xml:"artist" json:"artist"`
	Album  []ssChild     `xml:"album" json:"album"`
	Song   []ssChild     `xml:"song" json:"song"`
}

type ssGenres struct {
	Genre []ssGenre `xml:"genre" json:"genre"`
}

type ssGenre struct {
	Value      string `xml:",chardata" json:"value"`
	SongCount  int    `xml:"songCount,attr" json:"songCount"`
	AlbumCount int    `xml:"albumCount,attr" json:"albumCount"`
}

type ssPlaylists struct {
	Playlist []ssPlaylist `xml:"playlist" json:"playlist"`
}

type ssPlaylist struct {
	ID        string    `xml:"id,attr" json:"id"`
	Name      string    `xml:"name,attr" json:"name"`
	Comment   string    `xml:"comment,attr,omitempty" json:"comment,omitempty"`
	Owner     string    `xml:"owner,attr" json:"owner"`
	Public    bool      `xml:"public,attr" json:"public"`
	SongCount int       `xml:"songCount,attr" json:"songCount"`
	Duration  int       `xml:"duration,attr" json:"duration"`
	Created   string    `xml:"created,attr" json:"created"`
	Changed   string    `xml:"changed,attr" json:"changed"`
	CoverArt  string    `xml:"coverArt,attr,omitempty" json:"coverArt,omitempty"` // audiobook playlists: the book's cover
	Entry     []ssChild `xml:"entry" json:"entry,omitempty"`
}

func artistID(id int64) string   { return "a" + strconv.FormatInt(id, 10) }
func playlistID(id int64) string { return "p" + strconv.FormatInt(id, 10) }
func ssTime(t time.Time) string  { return t.UTC().Format(time.RFC3339) }

// ssAlbumOf: a release dir as an album (its title from the name, else the dir name).
func ssAlbumOf(f Folder) ssAlbum {
	a := ssAlbum{ID: dirID(f.ID), Name: f.Name, CoverArt: dirID(f.ID), SongCount: f.RelTracks, Duration: int((f.DurationMs + 500) / 1000),
		Created: ssTime(f.AddedAt)}
	if f.Title != nil && *f.Title != "" {
		a.Name = *f.Title
	}
	if f.Artist != nil {
		a.Artist = *f.Artist
	}
	if f.ArtistID != nil {
		a.ArtistID = artistID(*f.ArtistID)
	}
	if f.Year != nil {
		a.Year = int(*f.Year)
	}
	if f.Genre != nil {
		a.Genre = *f.Genre
	}
	return a
}

// ssLetter: the index letter of a sort name ("#" for anything but a–z).
func ssLetter(sortName string) string {
	if c := strings.TrimLeft(sortName, " "); c != "" && c[0] >= 'a' && c[0] <= 'z' {
		return strings.ToUpper(c[:1])
	}
	return "#"
}

// ssPage reads size (default def, at most ssMaxPage) and offset.
func ssPage(r *http.Request, sizeName, offsetName string, def int) (int, int) {
	return ssPageMax(r, sizeName, offsetName, def, ssMaxPage)
}

func ssPageMax(r *http.Request, sizeName, offsetName string, def, most int) (int, int) {
	return min(max(ssInt(r, sizeName, def), 0), most), max(ssInt(r, offsetName, 0), 0)
}

// ssStars sets "starred" (when favorited) on the albums, dirs and songs of a response.
func (s *Server) ssStars(ctx context.Context, uid int64, albums []ssAlbum, children ...[]ssChild) error {
	var dirs, tracks []int64
	for _, a := range albums {
		if id, ok := ssID(a.ID, 'd'); ok {
			dirs = append(dirs, id)
		}
	}
	for _, cs := range children {
		for _, c := range cs {
			if c.IsDir {
				if id, ok := ssID(c.ID, 'd'); ok {
					dirs = append(dirs, id)
				}
			} else if id, ok := ssID(c.ID, 't'); ok {
				tracks = append(tracks, id)
			}
		}
	}
	starred := map[string]string{}
	for _, q := range []struct {
		sql    string
		ids    []int64
		prefix func(int64) string
	}{
		{`SELECT folder_id, created_at FROM fav_folders WHERE user_id = $1 AND folder_id = ANY($2)`, dirs, dirID},
		{`SELECT track_id, created_at FROM fav_tracks WHERE user_id = $1 AND track_id = ANY($2)`, tracks, trackID},
	} {
		if len(q.ids) == 0 {
			continue
		}
		rows, err := s.pool.Query(ctx, q.sql, uid, q.ids)
		if err != nil {
			return err
		}
		var id int64
		var at time.Time
		if _, err := pgx.ForEachRow(rows, []any{&id, &at}, func() error {
			starred[q.prefix(id)] = ssTime(at)
			return nil
		}); err != nil {
			return err
		}
	}
	for i := range albums {
		albums[i].Starred = starred[albums[i].ID]
	}
	for _, cs := range children {
		for i := range cs {
			cs[i].Starred = starred[cs[i].ID]
		}
	}
	return s.ssBookmarkPositions(ctx, uid, tracks, children)
}

func ssSongList(tracks []Track) []ssChild {
	out := make([]ssChild, 0, len(tracks))
	for _, t := range tracks {
		out = append(out, ssSong(t))
	}
	return out
}

func ssAlbums(fs []Folder) []ssAlbum {
	out := make([]ssAlbum, 0, len(fs))
	for _, f := range fs {
		out = append(out, ssAlbumOf(f))
	}
	return out
}

func ssDirs(fs []Folder) []ssChild {
	out := make([]ssChild, 0, len(fs))
	for _, f := range fs {
		out = append(out, ssDirChild(f))
	}
	return out
}

// ---------- artists ----------

// ssAlbumCount: an artist's albums in the apps are the music releases and the audiobooks (authors).
const ssAlbumCount = `(release_count + book_count)`

type ssArtistRow struct {
	id       int64
	name     string
	albums   int
	sortName string
}

func (s *Server) ssArtistRows(ctx context.Context, sql string, args ...any) ([]ssArtistRow, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	var out []ssArtistRow
	var a ssArtistRow
	_, err = pgx.ForEachRow(rows, []any{&a.id, &a.name, &a.albums, &a.sortName}, func() error {
		out = append(out, a)
		return nil
	})
	return out, err
}

func (a ssArtistRow) artist() ssArtist {
	return ssArtist{ID: artistID(a.id), Name: a.name, CoverArt: artistID(a.id), AlbumCount: a.albums,
		SortName: a.name, Roles: ssArtistRoles} // not the internal sort key (padded numbers): apps apply ignoredArticles
}

// ssStarArtists sets "starred" on the favorite artists.
func (s *Server) ssStarArtists(ctx context.Context, uid int64, artists []*ssArtist) error {
	ids := make([]int64, 0, len(artists))
	for _, a := range artists {
		if id, ok := ssID(a.ID, 'a'); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx, `SELECT artist_id, created_at FROM fav_artists WHERE user_id = $1 AND artist_id = ANY($2)`, uid, ids)
	if err != nil {
		return err
	}
	starred := map[string]string{}
	var id int64
	var at time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &at}, func() error {
		starred[artistID(id)] = ssTime(at)
		return nil
	}); err != nil {
		return err
	}
	for _, a := range artists {
		a.Starred = starred[a.ID]
	}
	return nil
}

// ptrs: pointers to the elements of a slice (to set fields in place).
func ptrs[T any](vs []T) []*T {
	out := make([]*T, len(vs))
	for i := range vs {
		out[i] = &vs[i]
	}
	return out
}

// ssGetArtists: the release artists by letter, of one library (musicFolderId) or all.
func (s *Server) ssGetArtists(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	var rows []ssArtistRow
	var err error
	if v := r.Form.Get("musicFolderId"); v != "" {
		lib, perr := strconv.Atoi(v)
		if perr != nil {
			return nil, ssParamError("musicFolderId")
		}
		rows, err = s.ssArtistRows(r.Context(), `SELECT a.id, a.name, count(*)::int, a.sort_name FROM folders f
			JOIN artists a ON a.id = f.artist_id WHERE f.is_release AND f.library_id = $1 AND (a.release_count + a.book_count) >= $2
			GROUP BY a.id ORDER BY a.sort_name, a.id`, lib, s.ssArtistMin())
	} else {
		rows, err = s.ssArtistRows(r.Context(), `SELECT id, name, `+ssAlbumCount+`, sort_name FROM artists
			WHERE `+ssAlbumCount+` >= $1 ORDER BY sort_name, id`, s.ssArtistMin())
	}
	if err != nil {
		return nil, err
	}
	res := &ssArtistsID3{IgnoredArticles: strings.Join(s.cfg.SortArticles, " "), Index: []ssArtistIndex{}}
	for _, a := range rows {
		l := ssLetter(a.sortName)
		if n := len(res.Index); n == 0 || res.Index[n-1].Name != l {
			res.Index = append(res.Index, ssArtistIndex{Name: l})
		}
		ix := &res.Index[len(res.Index)-1]
		ix.Artist = append(ix.Artist, a.artist())
	}
	var all []*ssArtist
	for i := range res.Index {
		all = append(all, ptrs(res.Index[i].Artist)...)
	}
	if err := s.ssStarArtists(r.Context(), u.ID, all); err != nil {
		return nil, err
	}
	return &ssResponse{Artists: res}, nil
}

// ssGetArtist: an artist with its releases (oldest first).
func (s *Server) ssGetArtist(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	id, ok := ssID(r.Form.Get("id"), 'a')
	if !ok {
		return nil, ssParamError("id")
	}
	rows, err := s.ssArtistRows(r.Context(), `SELECT id, name, `+ssAlbumCount+`, sort_name FROM artists WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ssNotFound
	}
	a := rows[0].artist()
	fs, err := s.queryFolders(r.Context(), `WHERE f.is_release AND f.artist_id = $1 ORDER BY f.rel_year NULLS LAST, f.sort_name, f.id LIMIT 5000`, id)
	if err != nil {
		return nil, err
	}
	a.Album = ssAlbums(fs)
	a.AlbumCount = len(a.Album)
	if err := s.ssStars(r.Context(), u.ID, a.Album); err != nil {
		return nil, err
	}
	if err := s.ssStarArtists(r.Context(), u.ID, []*ssArtist{&a}); err != nil {
		return nil, err
	}
	return &ssResponse{Artist: &a}, nil
}

// ---------- albums and songs ----------

// ssGetAlbum: a release with its tracks in album order (its own files, then its disc dirs).
func (s *Server) ssGetAlbum(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	id, ok := ssID(r.Form.Get("id"), 'd')
	if !ok {
		return nil, ssParamError("id")
	}
	fs, err := s.queryFolders(r.Context(), `WHERE f.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(fs) == 0 {
		return nil, ssNotFound
	}
	a := ssAlbumOf(fs[0])
	tracks, err := s.queryTracks(r.Context(), `WHERE f.id = $1 OR (f.parent_id = $1 AND f.is_disc)
		ORDER BY f.path, t.root_idx, t.file_sort, t.id LIMIT 5000`, id)
	if err != nil {
		return nil, err
	}
	a.Song = ssSongList(tracks)
	a.SongCount = len(a.Song)
	albums := []ssAlbum{a}
	if err := s.ssStars(r.Context(), u.ID, albums, albums[0].Song); err != nil {
		return nil, err
	}
	return &ssResponse{Album: &albums[0]}, nil
}

func (s *Server) ssGetSong(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	id, ok := ssID(r.Form.Get("id"), 't')
	if !ok {
		return nil, ssParamError("id")
	}
	tracks, err := s.queryTracks(r.Context(), `WHERE t.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(tracks) == 0 {
		return nil, ssNotFound
	}
	songs := ssSongList(tracks)
	if err := s.ssStars(r.Context(), u.ID, nil, songs); err != nil {
		return nil, err
	}
	return &ssResponse{Song: &songs[0]}, nil
}

// ssAlbumFolders: one page of an album list (type random, newest, alphabeticalByName,
// alphabeticalByArtist, byYear, byGenre, starred, frequent, recent, highest).
func (s *Server) ssAlbumFolders(r *http.Request, u auth.User) ([]Folder, error) {
	size, offset := ssPage(r, "size", "offset", 10)
	join, where, order := "", "f.is_release", ""
	args := []any{}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	lib := 0
	if v := r.Form.Get("musicFolderId"); v != "" {
		var err error
		if lib, err = strconv.Atoi(v); err != nil || lib <= 0 {
			return nil, ssParamError("musicFolderId")
		}
		where += " AND f.library_id = " + arg(lib)
	}
	plays := func(agg string) {
		join = `JOIN (SELECT CASE WHEN tf.is_disc THEN tf.parent_id ELSE tf.id END AS rel, ` + agg + ` AS v FROM plays pl
			JOIN tracks tt ON tt.id = pl.track_id JOIN folders tf ON tf.id = tt.folder_id
			WHERE pl.user_id = ` + arg(u.ID) + ` GROUP BY 1) pc ON pc.rel = f.id `
		order = "pc.v DESC, f.id DESC"
	}
	switch r.Form.Get("type") {
	case "random":
		if lib == 0 { // no audiobooks among the random albums on an app's start page
			where += " AND " + musicOnly
		}
		order = "random()"
	case "newest":
		order = "f.added_at DESC, f.id DESC"
	case "alphabeticalByName":
		order = "lower(coalesce(f.rel_title, f.name)), f.id"
	case "alphabeticalByArtist":
		order = "lower(coalesce(f.rel_artist, '')), f.sort_name, f.id"
	case "byYear":
		from, to := ssInt(r, "fromYear", 0), ssInt(r, "toYear", 9999)
		if from <= to {
			where += fmt.Sprintf(" AND f.rel_year BETWEEN %s AND %s", arg(from), arg(to))
			order = "f.rel_year, f.sort_name, f.id"
		} else {
			where += fmt.Sprintf(" AND f.rel_year BETWEEN %s AND %s", arg(to), arg(from))
			order = "f.rel_year DESC, f.sort_name, f.id"
		}
	case "byGenre":
		g := r.Form.Get("genre")
		if g == "" {
			return nil, ssParamError("genre")
		}
		where += " AND " + ssGenreKey("f.genre") + " = " + ssGenreKey(arg(g)) // as getGenres merges them
		order = "f.sort_name, f.id"
	case "starred":
		join = "JOIN fav_folders ff ON ff.folder_id = f.id AND ff.user_id = " + arg(u.ID) + " "
		order = "ff.created_at DESC, f.id DESC"
	case "frequent", "highest": // no ratings: the most played
		plays("count(*)")
	case "recent":
		if lib > 0 && s.libraryKind(r.Context(), lib) == db.KindAudiobook {
			// audiobooks have no plays: the books the user is in come first (continue listening),
			// last listened first, then the finished ones
			join = "JOIN audiobook_progress ap ON ap.folder_id = f.id AND ap.user_id = " + arg(u.ID) + " "
			order = "(" + bookInProgress + ") DESC, ap.updated_at DESC, f.id DESC"
			break
		}
		plays("max(pl.played_at)")
	case "":
		return nil, ssParamError("type")
	default:
		return nil, ssParamError("type " + r.Form.Get("type"))
	}
	return s.queryFolders(r.Context(), join+"WHERE "+where+" ORDER BY "+order+
		" OFFSET "+arg(offset)+" LIMIT "+arg(size), args...)
}

func (s *Server) ssGetAlbumList2(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	fs, err := s.ssAlbumFolders(r, u)
	if err != nil {
		return nil, err
	}
	albums := ssAlbums(fs)
	if err := s.ssStars(r.Context(), u.ID, albums); err != nil {
		return nil, err
	}
	return &ssResponse{AlbumList2: &ssAlbumList2{Album: albums}}, nil
}

func (s *Server) ssGetAlbumList(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	fs, err := s.ssAlbumFolders(r, u)
	if err != nil {
		return nil, err
	}
	dirs := ssDirs(fs)
	if err := s.ssStars(r.Context(), u.ID, nil, dirs); err != nil {
		return nil, err
	}
	return &ssResponse{AlbumList: &ssAlbumList{Album: dirs}}, nil
}

// ---------- genres ----------

// ssGetGenres: the genres of one library (musicFolderId, an OpenSubsonic addition) or of all; an
// app that keeps music and audiobooks apart asks per library.
func (s *Server) ssGetGenres(_ http.ResponseWriter, r *http.Request, _ auth.User) (*ssResponse, error) {
	where, args := `is_release AND genre IS NOT NULL`, []any{}
	if v := r.Form.Get("musicFolderId"); v != "" {
		lib, err := strconv.Atoi(v)
		if err != nil {
			return nil, ssParamError("musicFolderId")
		}
		where += ` AND library_id = $1`
		args = append(args, lib)
	}
	rows, err := s.pool.Query(r.Context(), `SELECT genre, count(*)::int, coalesce(sum(rel_tracks), 0)::int FROM folders
		WHERE `+where+` GROUP BY genre ORDER BY genre`, args...)
	if err != nil {
		return nil, err
	}
	var all []ssGenre
	var g ssGenre
	if _, err := pgx.ForEachRow(rows, []any{&g.Value, &g.AlbumCount, &g.SongCount}, func() error {
		all = append(all, g)
		return nil
	}); err != nil {
		return nil, err
	}
	return &ssResponse{Genres: &ssGenres{Genre: mergeGenres(all)}}, nil
}

// mergeGenres joins the genres that differ only in case or spaces ("Acid", "acid", "Acid "): the
// counts add up, the name is the spelling with the most albums. Some apps (NaviBeat) keep genres by
// name without case and fail on such twins; byGenre and getSongsByGenre match the same way.
func mergeGenres(gs []ssGenre) []ssGenre {
	type agg struct {
		ssGenre
		best int // albums of the spelling shown
	}
	byKey := map[string]*agg{}
	var keys []string
	for _, g := range gs {
		name := strings.Join(strings.Fields(g.Value), " ")
		if name == "" {
			continue
		}
		k := strings.ToLower(name)
		a := byKey[k]
		if a == nil {
			a = &agg{ssGenre: ssGenre{Value: name}, best: -1}
			byKey[k] = a
			keys = append(keys, k)
		}
		a.AlbumCount += g.AlbumCount
		a.SongCount += g.SongCount
		if g.AlbumCount > a.best {
			a.Value, a.best = name, g.AlbumCount
		}
	}
	sort.Strings(keys)
	out := make([]ssGenre, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k].ssGenre)
	}
	return out
}

// ssGenreKey: the SQL of a genre as mergeGenres compares it (case and spaces left out).
func ssGenreKey(expr string) string {
	return `lower(btrim(regexp_replace(` + expr + `, '\s+', ' ', 'g')))`
}

// ssGetSongsByGenre: the tracks of the releases of a genre, release by release.
func (s *Server) ssGetSongsByGenre(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	g := r.Form.Get("genre")
	if g == "" {
		return nil, ssParamError("genre")
	}
	count, offset := ssPage(r, "count", "offset", 10)
	rels := `SELECT id FROM folders WHERE is_release AND ` + ssGenreKey("genre") + ` = ` + ssGenreKey("$1")
	args := []any{g, offset, count}
	if v := ssInt(r, "musicFolderId", 0); v > 0 {
		rels += ` AND library_id = $4`
		args = append(args, v)
	}
	tracks, err := s.queryTracks(r.Context(), `WHERE (f.id IN (`+rels+`) OR (f.is_disc AND f.parent_id IN (`+rels+`)))
		ORDER BY coalesce(p.sort_name, f.sort_name), f.path, t.root_idx, t.file_sort, t.id OFFSET $2 LIMIT $3`, args...)
	if err != nil {
		return nil, err
	}
	songs := ssSongList(tracks)
	if err := s.ssStars(r.Context(), u.ID, nil, songs); err != nil {
		return nil, err
	}
	return &ssResponse{SongsByGenre: &ssSongs{Song: songs}}, nil
}

// ---------- search ----------

type ssFound struct {
	artists []ssArtistRow
	folders []Folder
	tracks  []Track
}

// ssFind searches artists, releases and tracks. An empty query lists everything (apps sync the
// whole library this way): tracks then page by id, without a join for the skipped ones.
func (s *Server) ssFind(r *http.Request) (ssFound, error) {
	var f ssFound
	ctx := r.Context()
	q := strings.TrimSpace(strings.Trim(strings.TrimSpace(r.Form.Get("query")), `"`))
	aSize, aOff := ssPageMax(r, "artistCount", "artistOffset", 20, ssMaxArtistPage)
	alSize, alOff := ssPage(r, "albumCount", "albumOffset", 20)
	sSize, sOff := ssPage(r, "songCount", "songOffset", 20)
	lib := ssInt(r, "musicFolderId", 0)
	m := newMatcher(q)
	var err error
	if aSize > 0 {
		// without words it is the artist list of the app (its sync): only the artists with enough releases
		cond, args := "(a.release_count + a.book_count) >= $1", []any{s.ssArtistMin()}
		if !m.empty() {
			cond, args = m.where("a.search_text", 1)
		}
		if lib > 0 { // the artists with releases in this library, counted there
			args = append(args, lib)
			f.artists, err = s.ssArtistRows(ctx, fmt.Sprintf(`SELECT a.id, a.name, count(*)::int, a.sort_name FROM folders f
				JOIN artists a ON a.id = f.artist_id WHERE f.is_release AND f.library_id = $%d AND %s
				GROUP BY a.id ORDER BY a.sort_name, a.id OFFSET $%d LIMIT $%d`, len(args), cond, len(args)+1, len(args)+2),
				append(args, aOff, aSize)...)
		} else {
			f.artists, err = s.ssArtistRows(ctx, fmt.Sprintf(`SELECT a.id, a.name, `+ssAlbumCount+`, a.sort_name FROM artists a
				WHERE `+ssAlbumCount+` > 0 AND %s ORDER BY a.sort_name, a.id OFFSET $%d LIMIT $%d`, cond, len(args)+1, len(args)+2),
				append(args, aOff, aSize)...)
		}
		if err != nil {
			return f, err
		}
	}
	if alSize > 0 {
		where, args := "f.is_release", []any{}
		if !m.empty() {
			cond, a := m.where("f.search_text", 1)
			where, args = "f.is_release AND f.has_audio AND "+cond, a
		}
		if lib > 0 {
			args = append(args, lib)
			where += fmt.Sprintf(" AND f.library_id = $%d", len(args))
		}
		order := "f.id" // the sync: a stable order
		if !m.empty() {
			order = "f.sort_name, f.id"
		}
		f.folders, err = s.queryFolders(ctx, fmt.Sprintf(`WHERE %s ORDER BY %s OFFSET $%d LIMIT $%d`, where, order, len(args)+1, len(args)+2),
			append(args, alOff, alSize)...)
		if err != nil {
			return f, err
		}
	}
	if sSize > 0 && !m.shortOnly() { // short words only: too slow on the tracks (see matcher)
		cond, args, order := "true", []any{}, "t.id"
		if !m.empty() {
			cond, args = m.where("t.search_text", 1)
			order = "t.sort_key, t.id"
		}
		if lib > 0 {
			args = append(args, lib)
			cond += fmt.Sprintf(" AND t.folder_id IN (SELECT id FROM folders WHERE library_id = $%d)", len(args))
		}
		// OFFSET/LIMIT inside, joins outside: the skipped tracks are not joined
		inner := fmt.Sprintf(`SELECT * FROM tracks t WHERE %s ORDER BY %s OFFSET $%d LIMIT $%d`, cond, order, len(args)+1, len(args)+2)
		rows, err := s.pool.Query(ctx, `SELECT `+trackCols+` FROM (`+inner+`) t JOIN folders f ON f.id = t.folder_id
			LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id ORDER BY `+order, append(args, sOff, sSize)...)
		if err != nil {
			return f, err
		}
		if f.tracks, err = pgx.CollectRows(rows, scanTrack); err != nil {
			return f, err
		}
	}
	return f, nil
}

func (s *Server) ssSearch3(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	f, err := s.ssFind(r)
	if err != nil {
		return nil, err
	}
	res := &ssSearch3{Artist: []ssArtist{}, Album: ssAlbums(f.folders), Song: ssSongList(f.tracks)}
	for _, a := range f.artists {
		res.Artist = append(res.Artist, a.artist())
	}
	if err := s.ssStars(r.Context(), u.ID, res.Album, res.Song); err != nil {
		return nil, err
	}
	if err := s.ssStarArtists(r.Context(), u.ID, ptrs(res.Artist)); err != nil {
		return nil, err
	}
	return &ssResponse{SearchResult3: res}, nil
}

// ssSearch2: the dir view of search3; its artists are dirs, so it finds none (releases and
// tracks it does).
func (s *Server) ssSearch2(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	r.Form.Set("artistCount", "0")
	f, err := s.ssFind(r)
	if err != nil {
		return nil, err
	}
	res := &ssSearch2{Artist: []ssIndexItem{}, Album: ssDirs(f.folders), Song: ssSongList(f.tracks)}
	if err := s.ssStars(r.Context(), u.ID, nil, res.Album, res.Song); err != nil {
		return nil, err
	}
	return &ssResponse{SearchResult2: res}, nil
}

// ---------- favorites ----------

// ssStar stars or unstars: id (t<track>, d<dir> or a<artist>), albumId (d<release>), artistId
// (a<artist>).
func (s *Server) ssStar(on bool) ssHandler {
	return func(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
		ids := append(append(append([]string{}, r.Form["id"]...), r.Form["albumId"]...), r.Form["artistId"]...)
		for _, v := range ids {
			kind, prefix := "folders", byte('d')
			switch {
			case strings.HasPrefix(v, "t"):
				kind, prefix = "tracks", 't'
			case strings.HasPrefix(v, "a"):
				kind, prefix = "artists", 'a'
			}
			table, col, target, _ := favTable(kind)
			id, ok := ssID(v, prefix)
			if !ok {
				return nil, ssParamError("id")
			}
			var err error
			if on {
				_, err = s.pool.Exec(r.Context(), `INSERT INTO `+table+` (user_id, `+col+`) SELECT $1, id FROM `+target+` WHERE id = $2
					ON CONFLICT DO NOTHING`, u.ID, id)
			} else {
				_, err = s.pool.Exec(r.Context(), `DELETE FROM `+table+` WHERE user_id = $1 AND `+col+` = $2`, u.ID, id)
			}
			if err != nil {
				return nil, err
			}
		}
		return &ssResponse{}, nil
	}
}

// ssStarredArtists: the user's favorite artists, last favorited first.
func (s *Server) ssStarredArtists(ctx context.Context, uid int64) ([]ssArtist, error) {
	rows, err := s.pool.Query(ctx, `SELECT a.id, a.name, a.release_count + a.book_count, a.sort_name, fa.created_at FROM fav_artists fa
		JOIN artists a ON a.id = fa.artist_id WHERE fa.user_id = $1 ORDER BY fa.created_at DESC LIMIT 5000`, uid)
	if err != nil {
		return nil, err
	}
	out := []ssArtist{}
	var a ssArtistRow
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&a.id, &a.name, &a.albums, &a.sortName, &at}, func() error {
		v := a.artist()
		v.Starred = ssTime(at)
		out = append(out, v)
		return nil
	})
	return out, err
}

// ssStarredItems: the user's favorite dirs and tracks, last favorited first.
func (s *Server) ssStarredItems(ctx context.Context, uid int64) ([]Folder, []Track, error) {
	fs, err := s.queryFolders(ctx, `JOIN fav_folders ff ON ff.folder_id = f.id WHERE ff.user_id = $1
		ORDER BY ff.created_at DESC LIMIT 5000`, uid)
	if err != nil {
		return nil, nil, err
	}
	ts, err := s.queryTracks(ctx, `JOIN fav_tracks ft ON ft.track_id = t.id WHERE ft.user_id = $1
		ORDER BY ft.created_at DESC LIMIT 5000`, uid)
	return fs, ts, err
}

func (s *Server) ssGetStarred2(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	fs, ts, err := s.ssStarredItems(r.Context(), u.ID)
	if err != nil {
		return nil, err
	}
	var releases []Folder
	for _, f := range fs {
		if f.IsRelease {
			releases = append(releases, f)
		}
	}
	artists, err := s.ssStarredArtists(r.Context(), u.ID)
	if err != nil {
		return nil, err
	}
	res := &ssStarred2{Artist: artists, Album: ssAlbums(releases), Song: ssSongList(ts)}
	if err := s.ssStars(r.Context(), u.ID, res.Album, res.Song); err != nil {
		return nil, err
	}
	return &ssResponse{Starred2: res}, nil
}

func (s *Server) ssGetStarred(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	fs, ts, err := s.ssStarredItems(r.Context(), u.ID)
	if err != nil {
		return nil, err
	}
	res := &ssStarred{Artist: []ssIndexItem{}, Album: ssDirs(fs), Song: ssSongList(ts)}
	if err := s.ssStars(r.Context(), u.ID, nil, res.Album, res.Song); err != nil {
		return nil, err
	}
	return &ssResponse{Starred: res}, nil
}

// ---------- playlists ----------

var errSmartPlaylist = errors.New("a smart playlist is changed in pafs (generator), not from an app")

func ssPlaylistOf(p Playlist, owner string) ssPlaylist {
	sp := ssPlaylist{ID: playlistID(p.ID), Name: p.Name, Owner: owner, SongCount: p.Tracks, Duration: int((p.DurationMs + 500) / 1000),
		Created: ssTime(p.CreatedAt), Changed: ssTime(p.UpdatedAt)}
	if p.Rules != nil {
		sp.Comment = "smart playlist: " + strconv.Itoa(p.Rules.Max) + " " + p.Rules.Mode + ", drawn anew on every load"
		sp.SongCount = p.Rules.Max
	}
	return sp
}

func (s *Server) ssGetPlaylists(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	rows, err := s.pool.Query(r.Context(), `SELECT `+playlistCols+` WHERE p.user_id = $1 ORDER BY p.name, p.id`, u.ID)
	if err != nil {
		return nil, err
	}
	ps, err := pgx.CollectRows(rows, scanPlaylist)
	if err != nil {
		return nil, err
	}
	// the audiobooks the user is in come first (subsonic_bookplaylists.go)
	books, err := s.ssBookPlaylists(r.Context(), u)
	if err != nil {
		return nil, err
	}
	res := &ssPlaylists{Playlist: append([]ssPlaylist{}, books...)}
	for _, p := range ps {
		res.Playlist = append(res.Playlist, ssPlaylistOf(p, u.Username))
	}
	return &ssResponse{Playlists: res}, nil
}

// ssPlaylistWithEntries: a playlist with its tracks; a smart one is drawn now.
func (s *Server) ssPlaylistWithEntries(ctx context.Context, u auth.User, id int64) (*ssResponse, error) {
	p, err := s.playlist(ctx, u.ID, id)
	if errors.Is(err, errPlaylistNotFound) {
		return nil, ssNotFound
	}
	if err != nil {
		return nil, err
	}
	var tracks []Track
	if p.Rules != nil {
		d, err := s.draw(ctx, *p.Rules)
		if err != nil {
			return nil, err
		}
		tracks = d.Tracks
		if len(d.Releases) > 0 {
			ids := make([]int64, len(d.Releases))
			for i, f := range d.Releases {
				ids[i] = f.ID
			}
			if tracks, err = s.releaseTracks(ctx, ids); err != nil {
				return nil, err
			}
		}
	} else {
		tracks, err = s.queryTracks(ctx, `JOIN playlist_tracks pt ON pt.track_id = t.id WHERE pt.playlist_id = $1 ORDER BY pt.position`, id)
		if err != nil {
			return nil, err
		}
	}
	sp := ssPlaylistOf(p, u.Username)
	sp.Entry = ssSongList(tracks)
	sp.SongCount = len(sp.Entry)
	sp.Duration = 0
	for _, t := range tracks {
		if t.DurationMs != nil {
			sp.Duration += int(*t.DurationMs)
		}
	}
	sp.Duration = (sp.Duration + 500) / 1000
	if err := s.ssStars(ctx, u.ID, nil, sp.Entry); err != nil {
		return nil, err
	}
	return &ssResponse{Playlist: &sp}, nil
}

func (s *Server) ssGetPlaylist(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	if book, ok := bookPlaylistRef(r.Form.Get("id")); ok {
		return s.ssBookPlaylist(r.Context(), u, book)
	}
	id, ok := ssID(r.Form.Get("id"), 'p')
	if !ok {
		return nil, ssParamError("id")
	}
	return s.ssPlaylistWithEntries(r.Context(), u, id)
}

func ssTrackIDs(vs []string) ([]int64, error) {
	ids := make([]int64, 0, len(vs))
	for _, v := range vs {
		if v == "" { // NaviBeat sends empty ids in savePlayQueue
			continue
		}
		id, ok := ssID(v, 't')
		if !ok {
			return nil, ssParamError("songId")
		}
		ids = append(ids, id)
	}
	if len(ids) > maxPlaylistTracks {
		return nil, ssParamError(fmt.Sprintf("at most %d tracks", maxPlaylistTracks))
	}
	return ids, nil
}

// ssWritablePlaylist locks a static playlist of the user for a change.
func ssWritablePlaylist(ctx context.Context, tx pgx.Tx, uid, id int64) error {
	var smart bool
	err := tx.QueryRow(ctx, `SELECT rules IS NOT NULL FROM playlists WHERE id = $1 AND user_id = $2 FOR UPDATE`, id, uid).Scan(&smart)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ssNotFound
	case err != nil:
		return err
	case smart:
		return errSmartPlaylist
	}
	return nil
}

// ssCreatePlaylist: a new playlist (name, songId…), or the tracks of one replaced (playlistId,
// songId…).
func (s *Server) ssCreatePlaylist(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	if err := ssNoBookPlaylist(r, "playlistId"); err != nil {
		return nil, err
	}
	ids, err := ssTrackIDs(r.Form["songId"])
	if err != nil {
		return nil, err
	}
	var id int64
	if v := r.Form.Get("playlistId"); v != "" {
		var ok bool
		if id, ok = ssID(v, 'p'); !ok {
			return nil, ssParamError("playlistId")
		}
	}
	name := strings.TrimSpace(r.Form.Get("name"))
	if id == 0 && name == "" {
		return nil, ssParamError("name or playlistId")
	}
	err = pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		if id == 0 {
			if _, err := checkName(name); err != nil {
				return ssParamError("name")
			}
			if err := tx.QueryRow(r.Context(), `INSERT INTO playlists (user_id, name) VALUES ($1, $2) RETURNING id`, u.ID, name).Scan(&id); err != nil {
				return err
			}
		} else {
			if err := ssWritablePlaylist(r.Context(), tx, u.ID, id); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `DELETE FROM playlist_tracks WHERE playlist_id = $1`, id); err != nil {
				return err
			}
			if name != "" {
				if _, err := tx.Exec(r.Context(), `UPDATE playlists SET name = $2 WHERE id = $1`, id, name); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(r.Context(), `UPDATE playlists SET updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return insertPlaylistTracks(r.Context(), tx, id, 0, ids)
	})
	if err != nil {
		return nil, err
	}
	return s.ssPlaylistWithEntries(r.Context(), u, id)
}

// ssUpdatePlaylist: rename, add tracks (songIdToAdd…) and remove entries by position
// (songIndexToRemove…, positions before the change).
func (s *Server) ssUpdatePlaylist(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	if err := ssNoBookPlaylist(r, "playlistId"); err != nil {
		return nil, err
	}
	id, ok := ssID(r.Form.Get("playlistId"), 'p')
	if !ok {
		return nil, ssParamError("playlistId")
	}
	add, err := ssTrackIDs(r.Form["songIdToAdd"])
	if err != nil {
		return nil, err
	}
	remove := map[int]bool{}
	for _, v := range r.Form["songIndexToRemove"] {
		i, err := strconv.Atoi(v)
		if err != nil || i < 0 {
			return nil, ssParamError("songIndexToRemove")
		}
		remove[i] = true
	}
	name := strings.TrimSpace(r.Form.Get("name"))
	err = pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		if err := ssWritablePlaylist(r.Context(), tx, u.ID, id); err != nil {
			return err
		}
		if name != "" {
			if _, err := checkName(name); err != nil {
				return ssParamError("name")
			}
			if _, err := tx.Exec(r.Context(), `UPDATE playlists SET name = $2 WHERE id = $1`, id, name); err != nil {
				return err
			}
		}
		rows, err := tx.Query(r.Context(), `SELECT track_id FROM playlist_tracks WHERE playlist_id = $1 ORDER BY position`, id)
		if err != nil {
			return err
		}
		current, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		keep := make([]int64, 0, len(current)+len(add))
		for i, t := range current {
			if !remove[i] {
				keep = append(keep, t)
			}
		}
		keep = append(keep, add...)
		if len(keep) > maxPlaylistTracks {
			return ssParamError(fmt.Sprintf("at most %d tracks", maxPlaylistTracks))
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM playlist_tracks WHERE playlist_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `UPDATE playlists SET updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return insertPlaylistTracks(r.Context(), tx, id, 0, keep)
	})
	if err != nil {
		return nil, err
	}
	return &ssResponse{}, nil
}

func (s *Server) ssDeletePlaylist(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	if err := ssNoBookPlaylist(r, "id"); err != nil {
		return nil, err
	}
	id, ok := ssID(r.Form.Get("id"), 'p')
	if !ok {
		return nil, ssParamError("id")
	}
	tag, err := s.pool.Exec(r.Context(), `DELETE FROM playlists WHERE id = $1 AND user_id = $2`, id, u.ID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ssNotFound
	}
	return &ssResponse{}, nil
}
