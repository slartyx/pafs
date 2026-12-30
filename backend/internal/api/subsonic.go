package api

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/version"
)

// Subsonic / OpenSubsonic API (/rest/<method>[.view]) for apps like Symfonium, Tempus, Ultrasonic
// and DSub: browsing by dirs (music folders = libraries, indexes = the dirs on the top level,
// directories = dirs with their subdirs and tracks), streaming with the transcoding profiles,
// covers, scrobbling, random songs; the tag based views, search, favorites and playlists are in
// subsonic_lib.go.
//
// Ids are strings with a prefix: d<folder id> for dirs (a release is its dir and its album),
// t<track id>, a<artist id>, p<playlist id>.
// Apps log in with the user's app password, set in the settings (auth.SubsonicLogin); never with
// the login password.

const (
	subsonicAPIVersion = "1.16.1"
	subsonicType       = "pafs"
)

// Subsonic error codes
const (
	ssErrGeneric      = 0
	ssErrMissingParam = 10
	ssErrBadAuth      = 40
	ssErrAuthMethod   = 42
	ssErrNotFound     = 70
)

type ssResponse struct {
	XMLName       xml.Name `xml:"http://subsonic.org/restapi subsonic-response" json:"-"`
	Status        string   `xml:"status,attr" json:"status"`
	Version       string   `xml:"version,attr" json:"version"`
	Type          string   `xml:"type,attr" json:"type"`
	ServerVersion string   `xml:"serverVersion,attr" json:"serverVersion"`
	OpenSubsonic  bool     `xml:"openSubsonic,attr" json:"openSubsonic"`

	Error                  *ssError        `xml:"error,omitempty" json:"error,omitempty"`
	License                *ssLicense      `xml:"license,omitempty" json:"license,omitempty"`
	OpenSubsonicExtensions []ssExtension   `xml:"openSubsonicExtensions,omitempty" json:"openSubsonicExtensions,omitempty"`
	User                   *ssUser         `xml:"user,omitempty" json:"user,omitempty"`
	MusicFolders           *ssMusicFolders `xml:"musicFolders,omitempty" json:"musicFolders,omitempty"`
	Indexes                *ssIndexes      `xml:"indexes,omitempty" json:"indexes,omitempty"`
	Directory              *ssDirectory    `xml:"directory,omitempty" json:"directory,omitempty"`
	RandomSongs            *ssSongs        `xml:"randomSongs,omitempty" json:"randomSongs,omitempty"`
	ScanStatus             *ssScanStatus   `xml:"scanStatus,omitempty" json:"scanStatus,omitempty"`

	// tag based views (subsonic_lib.go)
	Artists       *ssArtistsID3 `xml:"artists,omitempty" json:"artists,omitempty"`
	Artist        *ssArtist     `xml:"artist,omitempty" json:"artist,omitempty"`
	Album         *ssAlbum      `xml:"album,omitempty" json:"album,omitempty"`
	Song          *ssChild      `xml:"song,omitempty" json:"song,omitempty"`
	AlbumList     *ssAlbumList  `xml:"albumList,omitempty" json:"albumList,omitempty"`
	AlbumList2    *ssAlbumList2 `xml:"albumList2,omitempty" json:"albumList2,omitempty"`
	Starred       *ssStarred    `xml:"starred,omitempty" json:"starred,omitempty"`
	Starred2      *ssStarred2   `xml:"starred2,omitempty" json:"starred2,omitempty"`
	Playlists     *ssPlaylists  `xml:"playlists,omitempty" json:"playlists,omitempty"`
	Playlist      *ssPlaylist   `xml:"playlist,omitempty" json:"playlist,omitempty"`
	Genres        *ssGenres     `xml:"genres,omitempty" json:"genres,omitempty"`
	SongsByGenre  *ssSongs      `xml:"songsByGenre,omitempty" json:"songsByGenre,omitempty"`
	SearchResult2 *ssSearch2    `xml:"searchResult2,omitempty" json:"searchResult2,omitempty"`
	SearchResult3 *ssSearch3    `xml:"searchResult3,omitempty" json:"searchResult3,omitempty"`

	// now playing, play queue (subsonic_play.go)
	NowPlaying *ssNowPlaying `xml:"nowPlaying,omitempty" json:"nowPlaying,omitempty"`
	PlayQueue  *ssPlayQueue  `xml:"playQueue,omitempty" json:"playQueue,omitempty"`

	// bookmarks: the listening positions of the audiobooks (subsonic_books.go)
	Bookmarks *ssBookmarks `xml:"bookmarks,omitempty" json:"bookmarks,omitempty"`

	// artist info: all fields present (some apps fail on an empty one), images = the artist's cover
	ArtistInfo  *ssArtistInfo `xml:"artistInfo,omitempty" json:"artistInfo,omitempty"`
	ArtistInfo2 *ssArtistInfo `xml:"artistInfo2,omitempty" json:"artistInfo2,omitempty"`

	// features pafs does not have: answered empty, so apps do not stumble over an error; the song
	// lists carry an empty song array
	AlbumInfo             *ssEmpty `xml:"albumInfo,omitempty" json:"albumInfo,omitempty"`
	TopSongs              *ssSongs `xml:"topSongs,omitempty" json:"topSongs,omitempty"`
	SimilarSongs          *ssSongs `xml:"similarSongs,omitempty" json:"similarSongs,omitempty"`
	SimilarSongs2         *ssSongs `xml:"similarSongs2,omitempty" json:"similarSongs2,omitempty"`
	Lyrics                *ssEmpty `xml:"lyrics,omitempty" json:"lyrics,omitempty"`
	Shares                *ssEmpty `xml:"shares,omitempty" json:"shares,omitempty"`
	Podcasts              *ssEmpty `xml:"podcasts,omitempty" json:"podcasts,omitempty"`
	NewestPodcasts        *ssEmpty `xml:"newestPodcasts,omitempty" json:"newestPodcasts,omitempty"`
	InternetRadioStations *ssEmpty `xml:"internetRadioStations,omitempty" json:"internetRadioStations,omitempty"`
}

type ssEmpty struct{}

type ssError struct {
	Code    int    `xml:"code,attr" json:"code"`
	Message string `xml:"message,attr" json:"message"`
}

type ssLicense struct {
	Valid bool `xml:"valid,attr" json:"valid"`
}

type ssExtension struct {
	Name     string `xml:"name,attr" json:"name"`
	Versions []int  `xml:"versions" json:"versions"`
}

type ssUser struct {
	Username            string `xml:"username,attr" json:"username"`
	ScrobblingEnabled   bool   `xml:"scrobblingEnabled,attr" json:"scrobblingEnabled"`
	AdminRole           bool   `xml:"adminRole,attr" json:"adminRole"`
	SettingsRole        bool   `xml:"settingsRole,attr" json:"settingsRole"`
	DownloadRole        bool   `xml:"downloadRole,attr" json:"downloadRole"`
	UploadRole          bool   `xml:"uploadRole,attr" json:"uploadRole"`
	PlaylistRole        bool   `xml:"playlistRole,attr" json:"playlistRole"`
	CoverArtRole        bool   `xml:"coverArtRole,attr" json:"coverArtRole"`
	CommentRole         bool   `xml:"commentRole,attr" json:"commentRole"`
	PodcastRole         bool   `xml:"podcastRole,attr" json:"podcastRole"`
	StreamRole          bool   `xml:"streamRole,attr" json:"streamRole"`
	JukeboxRole         bool   `xml:"jukeboxRole,attr" json:"jukeboxRole"`
	ShareRole           bool   `xml:"shareRole,attr" json:"shareRole"`
	VideoConversionRole bool   `xml:"videoConversionRole,attr" json:"videoConversionRole"`
	Folder              []int  `xml:"folder" json:"folder"`
}

type ssMusicFolders struct {
	MusicFolder []ssMusicFolder `xml:"musicFolder" json:"musicFolder"`
}

type ssMusicFolder struct {
	ID   int    `xml:"id,attr" json:"id"`
	Name string `xml:"name,attr" json:"name"`
}

type ssIndexes struct {
	LastModified    int64     `xml:"lastModified,attr" json:"lastModified"`
	IgnoredArticles string    `xml:"ignoredArticles,attr" json:"ignoredArticles"`
	Index           []ssIndex `xml:"index" json:"index"`
}

type ssIndex struct {
	Name   string        `xml:"name,attr" json:"name"`
	Artist []ssIndexItem `xml:"artist" json:"artist"`
}

type ssIndexItem struct {
	ID   string `xml:"id,attr" json:"id"`
	Name string `xml:"name,attr" json:"name"`
}

type ssDirectory struct {
	ID     string    `xml:"id,attr" json:"id"`
	Parent string    `xml:"parent,attr,omitempty" json:"parent,omitempty"`
	Name   string    `xml:"name,attr" json:"name"`
	Child  []ssChild `xml:"child" json:"child"`
}

// ssChild is a dir or a song.
type ssChild struct {
	ID          string `xml:"id,attr" json:"id"`
	Parent      string `xml:"parent,attr,omitempty" json:"parent,omitempty"`
	IsDir       bool   `xml:"isDir,attr" json:"isDir"`
	Title       string `xml:"title,attr" json:"title"`
	Album       string `xml:"album,attr,omitempty" json:"album,omitempty"`
	Artist      string `xml:"artist,attr,omitempty" json:"artist,omitempty"`
	Track       int    `xml:"track,attr,omitempty" json:"track,omitempty"`
	DiscNumber  int    `xml:"discNumber,attr,omitempty" json:"discNumber,omitempty"`
	Year        int    `xml:"year,attr,omitempty" json:"year,omitempty"`
	Genre       string `xml:"genre,attr,omitempty" json:"genre,omitempty"`
	CoverArt    string `xml:"coverArt,attr,omitempty" json:"coverArt,omitempty"`
	Size        int64  `xml:"size,attr,omitempty" json:"size,omitempty"`
	ContentType string `xml:"contentType,attr,omitempty" json:"contentType,omitempty"`
	Suffix      string `xml:"suffix,attr,omitempty" json:"suffix,omitempty"`
	Duration    int    `xml:"duration,attr,omitempty" json:"duration,omitempty"`
	BitRate     int    `xml:"bitRate,attr,omitempty" json:"bitRate,omitempty"`
	Path        string `xml:"path,attr,omitempty" json:"path,omitempty"`
	Created     string `xml:"created,attr,omitempty" json:"created,omitempty"`
	AlbumID     string `xml:"albumId,attr,omitempty" json:"albumId,omitempty"`
	ArtistID    string `xml:"artistId,attr,omitempty" json:"artistId,omitempty"` // apps open the artist of a song with it
	Type        string `xml:"type,attr,omitempty" json:"type,omitempty"`
	MediaType   string `xml:"mediaType,attr,omitempty" json:"mediaType,omitempty"` // OpenSubsonic
	Starred     string `xml:"starred,attr,omitempty" json:"starred,omitempty"`
	// the current chapter of an audiobook the user is in: where to go on, in ms
	BookmarkPosition int64 `xml:"bookmarkPosition,attr,omitempty" json:"bookmarkPosition,omitempty"`
}

type ssSongs struct {
	Song []ssChild `xml:"song" json:"song"`
}

type ssScanStatus struct {
	Scanning bool `xml:"scanning,attr" json:"scanning"`
}

// ssExtensions: the OpenSubsonic extensions pafs speaks.
var ssExtensions = []ssExtension{
	{Name: "formPost", Versions: []int{1}},
	{Name: "transcodeOffset", Versions: []int{1}},
}

type ssHandler func(w http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error)

// ssNotFound is answered as error 70.
var ssNotFound = errors.New("not found")

// ssParamError is answered as error 10.
type ssParamError string

func (e ssParamError) Error() string { return "missing or bad parameter: " + string(e) }

func (s *Server) subsonicMethods() map[string]ssHandler {
	empty := func(set func(*ssResponse)) ssHandler {
		return func(http.ResponseWriter, *http.Request, auth.User) (*ssResponse, error) {
			res := &ssResponse{}
			set(res)
			return res, nil
		}
	}
	return map[string]ssHandler{
		"ping":              empty(func(*ssResponse) {}),
		"getLicense":        empty(func(r *ssResponse) { r.License = &ssLicense{Valid: true} }),
		"getUser":           s.ssGetUser,
		"getMusicFolders":   s.ssGetMusicFolders,
		"getIndexes":        s.ssGetIndexes,
		"getMusicDirectory": s.ssGetMusicDirectory,
		"getRandomSongs":    s.ssGetRandomSongs,
		"scrobble":          s.ssScrobble,
		"getScanStatus":     empty(func(r *ssResponse) { r.ScanStatus = &ssScanStatus{Scanning: s.scanner.Status().Running} }),
		// tag based views, favorites, search, playlists (subsonic_lib.go)
		"getArtists":      s.ssGetArtists,
		"getArtist":       s.ssGetArtist,
		"getAlbum":        s.ssGetAlbum,
		"getSong":         s.ssGetSong,
		"getAlbumList":    s.ssGetAlbumList,
		"getAlbumList2":   s.ssGetAlbumList2,
		"getGenres":       s.ssGetGenres,
		"getSongsByGenre": s.ssGetSongsByGenre,
		"search2":         s.ssSearch2,
		"search3":         s.ssSearch3,
		"star":            s.ssStar(true),
		"unstar":          s.ssStar(false),
		"getStarred":      s.ssGetStarred,
		"getStarred2":     s.ssGetStarred2,
		"getPlaylists":    s.ssGetPlaylists,
		"getPlaylist":     s.ssGetPlaylist,
		"createPlaylist":  s.ssCreatePlaylist,
		"updatePlaylist":  s.ssUpdatePlaylist,
		"deletePlaylist":  s.ssDeletePlaylist,
		// now playing, play queue (subsonic_play.go)
		"getNowPlaying": s.ssGetNowPlaying,
		"getPlayQueue":  s.ssGetPlayQueue,
		"savePlayQueue": s.ssSavePlayQueue,
		// bookmarks = audiobook positions (subsonic_books.go)
		"getBookmarks":   s.ssGetBookmarks,
		"createBookmark": s.ssCreateBookmark,
		"deleteBookmark": s.ssDeleteBookmark,
		// what pafs does not have, answered empty (or just ok)
		"getArtistInfo":            s.ssGetArtistInfo,
		"getArtistInfo2":           s.ssGetArtistInfo,
		"getAlbumInfo":             empty(func(r *ssResponse) { r.AlbumInfo = &ssEmpty{} }),
		"getAlbumInfo2":            empty(func(r *ssResponse) { r.AlbumInfo = &ssEmpty{} }),
		"getTopSongs":              empty(func(r *ssResponse) { r.TopSongs = &ssSongs{Song: []ssChild{}} }),
		"getSimilarSongs":          empty(func(r *ssResponse) { r.SimilarSongs = &ssSongs{Song: []ssChild{}} }),
		"getSimilarSongs2":         empty(func(r *ssResponse) { r.SimilarSongs2 = &ssSongs{Song: []ssChild{}} }),
		"getLyrics":                empty(func(r *ssResponse) { r.Lyrics = &ssEmpty{} }),
		"getShares":                empty(func(r *ssResponse) { r.Shares = &ssEmpty{} }),
		"getPodcasts":              empty(func(r *ssResponse) { r.Podcasts = &ssEmpty{} }),
		"getNewestPodcasts":        empty(func(r *ssResponse) { r.NewestPodcasts = &ssEmpty{} }),
		"getInternetRadioStations": empty(func(r *ssResponse) { r.InternetRadioStations = &ssEmpty{} }),
	}
}

// subsonic answers /rest/<method>[.view].
func (s *Server) subsonic(w http.ResponseWriter, r *http.Request) {
	// no cookies are involved: any web client may call it
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// formPost: the parameters may come in a form body instead of the url
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		s.ssFail(w, r, ssErrGeneric, "bad request")
		return
	}
	method := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/"), ".view")
	if method == "getOpenSubsonicExtensions" { // open to everybody (OpenSubsonic)
		s.ssWrite(w, r, &ssResponse{OpenSubsonicExtensions: ssExtensions})
		return
	}
	u, ok := s.ssAuth(w, r)
	if !ok {
		return
	}
	if s.cfg.SubsonicLog && method != "getCoverArt" {
		defer ssLogCall(r, method, u.Username, time.Now())
	}
	switch method {
	case "stream", "download":
		s.ssStream(w, r, u, method == "download")
		return
	case "getCoverArt":
		s.ssCoverArt(w, r, u)
		return
	}
	h := s.subsonicMethods()[method]
	if h == nil {
		s.ssFail(w, r, ssErrGeneric, "not supported by pafs: "+method)
		return
	}
	res, err := h(w, r, u)
	var pe ssParamError
	switch {
	case errors.As(err, &pe):
		s.ssFail(w, r, ssErrMissingParam, err.Error())
	case errors.Is(err, ssNotFound):
		s.ssFail(w, r, ssErrNotFound, "not found")
	case errors.Is(err, errSmartPlaylist), errors.Is(err, errBookPlaylist):
		s.ssFail(w, r, ssErrGeneric, err.Error())
	case err != nil:
		slog.Error("subsonic", "method", method, "err", err)
		s.ssFail(w, r, ssErrGeneric, "server error")
	default:
		s.ssWrite(w, r, res)
	}
}

// ssAuth checks the credentials (apiKey, or u with t+s or p); on failure it has answered.
func (s *Server) ssAuth(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	q := r.Form
	c := auth.SubsonicCreds{User: q.Get("u"), Password: q.Get("p"), Token: q.Get("t"), Salt: q.Get("s"), APIKey: q.Get("apiKey")}
	u, err := s.auth.SubsonicLogin(r.Context(), clientIP(r, s.cfg.TrustedProxies), c)
	switch {
	case err == nil:
		return u, true
	case errors.Is(err, auth.ErrNoSubsonicAuth):
		s.ssFail(w, r, ssErrMissingParam, "missing credentials (u with t and s, or p)")
	case errors.Is(err, auth.ErrSubsonicAPIKey):
		s.ssFail(w, r, ssErrAuthMethod, err.Error())
	case errors.Is(err, auth.ErrSubsonicBadAuth):
		s.ssFail(w, r, ssErrBadAuth, "wrong username or app password (settings > subsonic apps)")
	case errors.Is(err, auth.ErrThrottle):
		s.ssFail(w, r, ssErrBadAuth, err.Error())
	default:
		slog.Error("subsonic login", "err", err)
		s.ssFail(w, r, ssErrGeneric, "server error")
	}
	return auth.User{}, false
}

func (s *Server) ssFail(w http.ResponseWriter, r *http.Request, code int, msg string) {
	if s.cfg.SubsonicLog {
		slog.Info("subsonic error", "path", r.URL.Path, "code", code, "message", msg, "app", r.Form.Get("c"))
	}
	s.ssWrite(w, r, &ssResponse{Status: "failed", Error: &ssError{Code: code, Message: msg}})
}

// ssWrite sends the response as XML (default) or JSON (f=json; jsonp is answered as json).
func (s *Server) ssWrite(w http.ResponseWriter, r *http.Request, res *ssResponse) {
	if res.Status == "" {
		res.Status = "ok"
	}
	res.Version, res.Type, res.ServerVersion, res.OpenSubsonic = subsonicAPIVersion, subsonicType, version.String(), true
	s.ssArtistImages(r, res)
	var buf bytes.Buffer
	ext := "xml"
	if f := r.Form.Get("f"); f == "json" || f == "jsonp" {
		ext = "json"
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false) // urls with & as they are, not &
		enc.Encode(map[string]*ssResponse{"subsonic-response": res})
	} else {
		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		buf.WriteString(xml.Header)
		xml.NewEncoder(&buf).Encode(res)
	}
	if s.cfg.SubsonicLog {
		s.ssKeepAnswer(r, ext, buf.Bytes())
	}
	w.Write(buf.Bytes())
}

// ssKeepAnswer (setting SUBSONIC_LOG): logs the format and size of an answer and keeps the last one
// of each method in <cache dir>/subsonic-log/<method>.<json|xml>, to see exactly what an app gets.
// The files may hold the app's credentials (image urls of getArtistInfo): they stay on this machine.
func (s *Server) ssKeepAnswer(r *http.Request, ext string, body []byte) {
	method := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/"), ".view")
	if method == "" || strings.ContainsAny(method, `/\.:`) {
		return
	}
	slog.Info("subsonic answer", "method", method, "format", ext, "bytes", len(body), "app", r.Form.Get("c"))
	dir := filepath.Join(s.cfg.CacheDir, "subsonic-log")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		slog.Warn("subsonic log", "err", err)
		return
	}
	file := filepath.Join(dir, method+"."+ext)
	os.Chmod(dir, 0o700) // both may be there already, readable for all by older versions
	os.Chmod(file, 0o600)
	if err := os.WriteFile(file, body, 0o600); err != nil {
		slog.Warn("subsonic log", "err", err)
	}
}

// ssID reads a prefixed id ("d12", "t34"); a bare number is taken as is.
func ssID(v string, prefix byte) (int64, bool) {
	if v != "" && v[0] == prefix {
		v = v[1:]
	}
	id, err := strconv.ParseInt(v, 10, 64)
	return id, err == nil && id > 0
}

func dirID(id int64) string   { return "d" + strconv.FormatInt(id, 10) }
func trackID(id int64) string { return "t" + strconv.FormatInt(id, 10) }

func ssInt(r *http.Request, name string, def int) int {
	if v, err := strconv.Atoi(r.Form.Get(name)); err == nil {
		return v
	}
	return def
}

func (s *Server) ssGetUser(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	name := r.Form.Get("username")
	if name == "" {
		return nil, ssParamError("username")
	}
	if !strings.EqualFold(name, u.Username) && !u.IsAdmin {
		return nil, ssNotFound
	}
	if !strings.EqualFold(name, u.Username) { // admins may ask for others
		var other auth.User
		if err := s.pool.QueryRow(r.Context(), `SELECT id, username, is_admin FROM users WHERE lower(username) = lower($1)`, name).
			Scan(&other.ID, &other.Username, &other.IsAdmin); err != nil {
			return nil, ssNotFound
		}
		u = other
	}
	folders, err := s.ssLibraries(r.Context())
	if err != nil {
		return nil, err
	}
	ids := make([]int, len(folders))
	for i, f := range folders {
		ids[i] = f.ID
	}
	return &ssResponse{User: &ssUser{Username: u.Username, ScrobblingEnabled: true, AdminRole: u.IsAdmin, DownloadRole: u.MayDownload(),
		PlaylistRole: true, CoverArtRole: true, StreamRole: true, Folder: ids}}, nil
}

// ssLibraries: music folders are the libraries, music and audiobook ones alike. An app keeps them
// apart by asking with musicFolderId, which every list and search here follows.
func (s *Server) ssLibraries(ctx context.Context) ([]ssMusicFolder, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name FROM libraries WHERE enabled ORDER BY position, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ssMusicFolder{}
	for rows.Next() {
		var f ssMusicFolder
		if err := rows.Scan(&f.ID, &f.Name); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Server) ssGetMusicFolders(_ http.ResponseWriter, r *http.Request, _ auth.User) (*ssResponse, error) {
	f, err := s.ssLibraries(r.Context())
	return &ssResponse{MusicFolders: &ssMusicFolders{MusicFolder: f}}, err
}

// ssLastModified: the end of the last scan, in ms (apps reload their indexes when it changes).
func (s *Server) ssLastModified(ctx context.Context) int64 {
	var t *time.Time
	s.pool.QueryRow(ctx, `SELECT max(finished_at) FROM scan_runs`).Scan(&t)
	if t == nil {
		return 0
	}
	return t.UnixMilli()
}

// ssGetIndexes: the dirs on the top level of one library (musicFolderId) or of all, by letter.
func (s *Server) ssGetIndexes(_ http.ResponseWriter, r *http.Request, _ auth.User) (*ssResponse, error) {
	where, args := `p.parent_id IS NULL AND f.has_audio`, []any{}
	if v := r.Form.Get("musicFolderId"); v != "" {
		lib, err := strconv.Atoi(v)
		if err != nil {
			return nil, ssParamError("musicFolderId")
		}
		where += ` AND f.library_id = $1`
		args = append(args, lib)
	}
	rows, err := s.pool.Query(r.Context(), `SELECT f.id, f.name, f.sort_name FROM folders f JOIN folders p ON p.id = f.parent_id
		JOIN libraries lb ON lb.id = f.library_id WHERE lb.enabled AND `+where+` ORDER BY f.sort_name, f.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byLetter := map[string]*ssIndex{}
	var order []string
	for rows.Next() {
		var id int64
		var name, folded string
		if err := rows.Scan(&id, &name, &folded); err != nil {
			return nil, err
		}
		letter := "#"
		if c := strings.TrimLeft(folded, " "); c != "" && c[0] >= 'a' && c[0] <= 'z' {
			letter = strings.ToUpper(c[:1])
		}
		ix := byLetter[letter]
		if ix == nil {
			ix = &ssIndex{Name: letter}
			byLetter[letter] = ix
			order = append(order, letter)
		}
		ix.Artist = append(ix.Artist, ssIndexItem{ID: dirID(id), Name: name})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// "#" first, then A–Z
	res := &ssIndexes{LastModified: s.ssLastModified(r.Context()), IgnoredArticles: strings.Join(s.cfg.SortArticles, " "), Index: []ssIndex{}}
	if ix := byLetter["#"]; ix != nil {
		res.Index = append(res.Index, *ix)
	}
	letters := make([]string, 0, len(order))
	for _, l := range order {
		if l != "#" {
			letters = append(letters, l)
		}
	}
	slices.Sort(letters)
	for _, l := range letters {
		res.Index = append(res.Index, *byLetter[l])
	}
	return &ssResponse{Indexes: res}, nil
}

// ssGetMusicDirectory: a dir with its subdirs (disc dirs too) and its own tracks.
func (s *Server) ssGetMusicDirectory(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	id, ok := ssID(r.Form.Get("id"), 'd')
	if !ok {
		return nil, ssParamError("id")
	}
	dir, err := s.queryFolders(r.Context(), `WHERE f.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(dir) == 0 {
		return nil, ssNotFound
	}
	d := dir[0]
	res := &ssDirectory{ID: dirID(d.ID), Name: d.Name, Child: []ssChild{}}
	if d.ParentID != nil {
		res.Parent = dirID(*d.ParentID)
	}
	subdirs, err := s.queryFolders(r.Context(), `WHERE f.parent_id = $1 AND f.has_audio ORDER BY f.sort_name, f.id LIMIT 20000`, id)
	if err != nil {
		return nil, err
	}
	for _, f := range subdirs {
		res.Child = append(res.Child, ssDirChild(f))
	}
	tracks, err := s.queryTracks(r.Context(), `WHERE f.id = $1 ORDER BY t.root_idx, t.file_sort, t.id LIMIT 20000`, id)
	if err != nil {
		return nil, err
	}
	for _, t := range tracks {
		res.Child = append(res.Child, ssSong(t))
	}
	// favorites, and where the user is when this is an audiobook
	if err := s.ssStars(r.Context(), u.ID, nil, res.Child); err != nil {
		return nil, err
	}
	return &ssResponse{Directory: res}, nil
}

func ssDirChild(f Folder) ssChild {
	c := ssChild{ID: dirID(f.ID), IsDir: true, Title: f.Name, Created: f.AddedAt.UTC().Format(time.RFC3339)}
	if f.ParentID != nil {
		c.Parent = dirID(*f.ParentID)
	}
	if f.IsRelease || f.IsDisc {
		c.CoverArt = dirID(f.ID)
		c.MediaType = "album"
		if f.Artist != nil {
			c.Artist = *f.Artist
		}
		if f.ArtistID != nil {
			c.ArtistID = artistID(*f.ArtistID)
		}
		if f.Title != nil {
			c.Album = *f.Title
		}
		if f.Year != nil {
			c.Year = int(*f.Year)
		}
		if f.Genre != nil {
			c.Genre = *f.Genre
		}
	}
	return c
}

func ssSong(t Track) ssChild {
	c := ssChild{ID: trackID(t.ID), Parent: dirID(t.FolderID), Title: t.Title, Size: t.Size, Suffix: t.Format,
		ContentType: "audio/mpeg", CoverArt: dirID(t.ReleaseID), AlbumID: dirID(t.ReleaseID), Type: "music", MediaType: "song",
		Path: t.path + "/" + t.Filename, Created: t.Date.UTC().Format(time.RFC3339), Album: t.Release}
	if t.Format == "flac" {
		c.ContentType = "audio/flac"
	}
	if t.Album != nil && *t.Album != "" {
		c.Album = *t.Album
	}
	if t.Artist != nil {
		c.Artist = *t.Artist
	}
	if t.ArtistID != nil {
		c.ArtistID = artistID(*t.ArtistID)
	}
	if t.TrackNo != nil {
		c.Track = int(*t.TrackNo)
	}
	if t.DiscNo != nil {
		c.DiscNumber = int(*t.DiscNo)
	}
	if t.Year != nil {
		c.Year = int(*t.Year)
	}
	if t.Genre != nil {
		c.Genre = *t.Genre
	}
	if t.DurationMs != nil {
		c.Duration = int((*t.DurationMs + 500) / 1000)
	}
	if t.Bitrate != nil {
		c.BitRate = int(*t.Bitrate)
	}
	return c
}

// ssGetRandomSongs draws with the generator (size, genre, fromYear, toYear, musicFolderId).
func (s *Server) ssGetRandomSongs(_ http.ResponseWriter, r *http.Request, _ auth.User) (*ssResponse, error) {
	rules := Rules{Max: min(max(ssInt(r, "size", 10), 1), 500), Mode: genModeTracks}
	if g := r.Form.Get("genre"); g != "" {
		rules.Genres = []string{g}
	}
	if v := ssInt(r, "fromYear", 0); v > 0 {
		rules.YearFrom = &v
	}
	if v := ssInt(r, "toYear", 0); v > 0 {
		rules.YearTo = &v
	}
	if v := ssInt(r, "musicFolderId", 0); v > 0 {
		rules.Library = &v
	}
	if err := rules.check(); err != nil {
		return nil, ssParamError(err.Error())
	}
	d, err := s.draw(r.Context(), rules)
	if err != nil {
		return nil, err
	}
	songs := &ssSongs{Song: []ssChild{}}
	for _, t := range d.Tracks {
		songs.Song = append(songs.Song, ssSong(t))
	}
	return &ssResponse{RandomSongs: songs}, nil
}

// ssScrobble records plays (submission=true, the default; one per id). "now playing"
// (submission=false) is shown in the online list (see ssNowPlaying), not kept. For a chapter of an
// audiobook both move the listening position instead (no play is counted, see insertPlay).
func (s *Server) ssScrobble(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	ids := r.Form["id"]
	if len(ids) == 0 {
		return nil, ssParamError("id")
	}
	if r.Form.Get("submission") == "false" {
		return s.ssNowPlaying(r, u, ids[len(ids)-1])
	}
	for _, v := range ids {
		id, ok := ssID(v, 't')
		if !ok {
			return nil, ssParamError("id")
		}
		if _, err := s.insertPlay(r.Context(), u.ID, id); err != nil {
			return nil, err
		}
		if _, err := s.saveProgress(r.Context(), u.ID, id, 0, false, progressScrobbled, ssClient(r)); err != nil {
			return nil, err
		}
	}
	return &ssResponse{}, nil
}

// ssStream plays a track through the normal stream handler: the original file (range requests),
// or a transcoding profile picked from maxBitRate / format (see ssQuality); timeOffset is the
// start of a transcoded stream (OpenSubsonic transcodeOffset). download is always the original.
func (s *Server) ssStream(w http.ResponseWriter, r *http.Request, u auth.User, download bool) {
	id, ok := ssID(r.Form.Get("id"), 't')
	if !ok {
		s.ssFail(w, r, ssErrMissingParam, "missing or bad parameter: id")
		return
	}
	q := url.Values{}
	if !download {
		var kbps *int32
		var format string
		err := s.pool.QueryRow(r.Context(), `SELECT bitrate_kbps, CASE format WHEN 2 THEN 'flac' ELSE 'mp3' END FROM tracks WHERE id = $1`, id).Scan(&kbps, &format)
		if err != nil {
			s.ssFail(w, r, ssErrNotFound, "track not found")
			return
		}
		src := 0
		if kbps != nil {
			src = int(*kbps)
		}
		if p := ssQuality(r.Form.Get("format"), ssInt(r, "maxBitRate", 0), format, src, s.ffmpeg != nil); p != "" {
			q.Set("quality", p)
			if t := r.Form.Get("timeOffset"); t != "" {
				q.Set("t", t)
			}
		}
	}
	r2 := r.Clone(context.WithValue(r.Context(), ctxKey{}, u))
	r2.SetPathValue("id", strconv.FormatInt(id, 10))
	r2.URL.RawQuery = q.Encode()
	if download { // the same rules as the download in the web UI
		s.trackDownload(w, r2)
		return
	}
	s.stream(w, r2)
}

// ssQuality picks the transcoding profile for a stream request; "" plays the original. The
// original plays when the app asks for it (format=raw), sets no limit, or the file is within the
// limit; else the largest opus profile within maxBitRate (mp3 192k when it asks for mp3).
func ssQuality(format string, maxBitRate int, srcFormat string, srcKbps int, canTranscode bool) string {
	format = strings.ToLower(format)
	if !canTranscode || format == "raw" {
		return ""
	}
	if format == "mp3" {
		if srcFormat == "mp3" && (maxBitRate == 0 || (srcKbps > 0 && srcKbps <= maxBitRate)) {
			return ""
		}
		return "mp3192"
	}
	if maxBitRate == 0 {
		if format == "opus" || format == "ogg" || format == "webm" {
			return "opus192"
		}
		return ""
	}
	if srcKbps > 0 && srcKbps <= maxBitRate {
		return ""
	}
	switch {
	case maxBitRate >= 192:
		return "opus192"
	case maxBitRate >= 128:
		return "opus128"
	default:
		return "opus64"
	}
}

// ssCoverArt sends the cover of a release (id d<dir>, or t<track> for its release, a<artist> for
// the newest release of the artist); 404 when it has none, apps then show their placeholder. size
// is not used: covers are kept at 600 px.
func (s *Server) ssCoverArt(w http.ResponseWriter, r *http.Request, u auth.User) {
	v := r.Form.Get("id")
	var folder int64
	if strings.HasPrefix(v, "t") {
		id, ok := ssID(v, 't')
		if !ok || s.pool.QueryRow(r.Context(), `SELECT folder_id FROM tracks WHERE id = $1`, id).Scan(&folder) != nil {
			ssPlaceholder(w)
			return
		}
	} else if strings.HasPrefix(v, "a") {
		id, ok := ssID(v, 'a')
		if !ok || s.pool.QueryRow(r.Context(), `SELECT id FROM folders WHERE is_release AND artist_id = $1
			ORDER BY dir_mtime DESC, id DESC LIMIT 1`, id).Scan(&folder) != nil {
			ssPlaceholder(w)
			return
		}
	} else if id, ok := ssID(v, 'd'); ok {
		folder = id
	} else {
		s.ssFail(w, r, ssErrMissingParam, "missing or bad parameter: id")
		return
	}
	r2 := r.Clone(context.WithValue(r.Context(), ctxKey{}, u))
	r2.SetPathValue("id", strconv.FormatInt(folder, 10))
	r2.URL.RawQuery = ""
	s.releaseCover(&placeholderOn404{ResponseWriter: w}, r2)
}

// Like Navidrome, getCoverArt answers a missing cover with a placeholder image instead of 404:
// apps made for Navidrome may take a 404 for a broken server.

var placeholderPNG = sync.OnceValue(func() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 300, 300))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{0x2a, 0x2f, 0x38, 0xff}}, image.Point{}, draw.Src)
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
})

func ssPlaceholder(w http.ResponseWriter) {
	h := w.Header()
	h.Del("Content-Length")
	h.Del("ETag")
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", "private, no-cache") // a cover found later shows up
	w.WriteHeader(http.StatusOK)
	w.Write(placeholderPNG())
}

// placeholderOn404 turns a 404 of releaseCover into the placeholder image (and drops its body).
type placeholderOn404 struct {
	http.ResponseWriter
	swallow bool
}

func (p *placeholderOn404) WriteHeader(code int) {
	if code == http.StatusNotFound {
		p.swallow = true
		ssPlaceholder(p.ResponseWriter)
		return
	}
	p.ResponseWriter.WriteHeader(code)
}

func (p *placeholderOn404) Write(b []byte) (int, error) {
	if p.swallow {
		return len(b), nil
	}
	return p.ResponseWriter.Write(b)
}

func (p *placeholderOn404) Unwrap() http.ResponseWriter { return p.ResponseWriter }

// ssArtistImages sets artistImageUrl on a single artist (getArtist). Not in the lists: a signed url
// per artist made getArtists three times as large (38 MB for 120,000 artists); apps there use coverArt.
func (s *Server) ssArtistImages(r *http.Request, res *ssResponse) {
	if res.Artist != nil {
		res.Artist.ArtistImageURL = s.ssCoverURL(r, res.Artist.ID, 600)
	}
}

// ---------- the app password in the settings ----------

func (s *Server) subsonicInfo(w http.ResponseWriter, r *http.Request) {
	created, used, err := s.auth.SubsonicInfo(r.Context(), currentUser(r).ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"enabled": created != nil, "createdAt": created, "lastUsedAt": used})
}

// setSubsonicPassword sets the app password ({password}); an old one stops working.
func (s *Server) setSubsonicPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "expected {password}")
		return
	}
	err := s.auth.SetSubsonicPassword(r.Context(), currentUser(r).ID, req.Password)
	if errors.Is(err, auth.ErrSubsonicPassword) || errors.Is(err, auth.ErrSubsonicSamePasswd) {
		fail(w, 400, err.Error())
		return
	}
	if errors.Is(err, auth.ErrSubsonicTries) {
		fail(w, http.StatusTooManyRequests, err.Error())
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// subsonicPassword: the user's own app password, shown on request in settings > subsonic apps.
func (s *Server) subsonicPassword(w http.ResponseWriter, r *http.Request) {
	pw, err := s.auth.SubsonicPassword(r.Context(), currentUser(r).ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if pw == "" {
		fail(w, 404, "no app password yet")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"password": pw})
}

func (s *Server) deleteSubsonicPassword(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.DeleteSubsonicPassword(r.Context(), currentUser(r).ID); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ssHiddenParams: the credentials and the parameters every call carries; ssLogCall leaves them out.
var ssHiddenParams = map[string]bool{"u": true, "p": true, "t": true, "s": true, "apiKey": true, "c": true, "v": true, "f": true}

// ssLogCall logs one call of a Subsonic app (setting SUBSONIC_LOG), to see which methods and
// parameters an app really uses: method, user, app (c), the other parameters without credentials.
func ssLogCall(r *http.Request, method, user string, start time.Time) {
	keys := make([]string, 0, len(r.Form))
	for k := range r.Form {
		if !ssHiddenParams[k] {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		for _, v := range r.Form[k] {
			if b.Len() > 400 {
				b.WriteString(" …")
				break
			}
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			if len(v) > 80 {
				v = v[:80] + "…"
			}
			b.WriteString(k + "=" + v)
		}
	}
	slog.Info("subsonic call", "method", method, "user", user, "app", r.Form.Get("c"), "v", r.Form.Get("v"),
		"params", b.String(), "took", time.Since(start).Round(time.Millisecond))
}

// ---------- artist info ----------

// ssArtistInfo answers getArtistInfo(2). pafs has no biography or similar artists for the apps
// (yet), but every field is there: NaviBeat fails on the artist page when the answer is empty.
// The image urls point to the artist's cover (its latest release), with the caller's own credentials.
type ssArtistInfo struct {
	Biography      string     `xml:"biography" json:"biography"`
	MusicBrainzID  string     `xml:"musicBrainzId" json:"musicBrainzId"`
	LastFmURL      string     `xml:"lastFmUrl" json:"lastFmUrl"`
	SmallImageURL  string     `xml:"smallImageUrl" json:"smallImageUrl"`
	MediumImageURL string     `xml:"mediumImageUrl" json:"mediumImageUrl"`
	LargeImageURL  string     `xml:"largeImageUrl" json:"largeImageUrl"`
	SimilarArtist  []ssArtist `xml:"similarArtist" json:"similarArtist"`
}

func (s *Server) ssGetArtistInfo(_ http.ResponseWriter, r *http.Request, _ auth.User) (*ssResponse, error) {
	id := r.Form.Get("id")
	if id == "" {
		return nil, ssParamError("id")
	}
	info := &ssArtistInfo{SimilarArtist: []ssArtist{}}
	info.SmallImageURL = s.ssCoverURL(r, id, 150)
	info.MediumImageURL = s.ssCoverURL(r, id, 300)
	info.LargeImageURL = s.ssCoverURL(r, id, 600)
	if strings.HasSuffix(strings.TrimSuffix(r.URL.Path, ".view"), "2") {
		return &ssResponse{ArtistInfo2: info}, nil
	}
	return &ssResponse{ArtistInfo: info}, nil
}

// ssCoverURL: an absolute getCoverArt url for id, signed with the credentials of the request (the
// app fetches it as it is).
func (s *Server) ssCoverURL(r *http.Request, id string, size int) string {
	q := url.Values{"id": {id}, "size": {strconv.Itoa(size)}}
	for _, k := range []string{"u", "t", "s", "p", "apiKey", "v", "c"} {
		if v := r.Form.Get(k); v != "" {
			q.Set(k, v)
		}
	}
	scheme := "http"
	if s.isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/rest/getCoverArt?" + q.Encode()
}
