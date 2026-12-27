package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/auth"
)

// The audiobooks a user is in, as playlists for the apps: one playlist "▶ <book>" per audiobook in
// progress, last listened first, ahead of the user's own playlists. It starts at the current chapter
// and holds the rest of the book; that chapter carries bookmarkPosition. It is made anew on every
// load (a finished book drops out, a started one comes in) and cannot be changed from an app.
// Listening moves the position as usual (savePlayQueue, scrobble). Apps without audiobook support
// (NaviBeat, Android Auto) reach the books this way.

const maxBookPlaylists = 50

var errBookPlaylist = errors.New("an audiobook playlist follows the listening position; it is not changed from an app")

func bookPlaylistID(folder int64) string { return "b" + strconv.FormatInt(folder, 10) }

// bookPlaylistRef: id of an audiobook playlist ("b<folder>"); ok false for any other id.
func bookPlaylistRef(v string) (int64, bool) {
	if len(v) < 2 || v[0] != 'b' {
		return 0, false
	}
	id, err := strconv.ParseInt(v[1:], 10, 64)
	return id, err == nil
}

type bookInList struct {
	folder  Folder
	current int64 // the current chapter
	at      time.Time
}

// ssBooksInProgress: the audiobooks the user is in, last listened first (one: only that book).
func (s *Server) ssBooksInProgress(ctx context.Context, uid, only int64) ([]bookInList, error) {
	sql := `SELECT ap.folder_id, ap.track_id, ap.updated_at FROM audiobook_progress ap JOIN folders f ON f.id = ap.folder_id
		WHERE ap.user_id = $1 AND ap.track_id IS NOT NULL AND ` + bookInProgress + ` AND f.is_release AND ` + audiobookOnly
	args := []any{uid}
	if only > 0 {
		sql += ` AND ap.folder_id = $2`
		args = append(args, only)
	}
	rows, err := s.pool.Query(ctx, sql+` ORDER BY ap.updated_at DESC LIMIT `+strconv.Itoa(maxBookPlaylists), args...)
	if err != nil {
		return nil, err
	}
	var books []bookInList
	var b bookInList
	if _, err := pgx.ForEachRow(rows, []any{&b.folder.ID, &b.current, &b.at}, func() error {
		books = append(books, b)
		return nil
	}); err != nil || len(books) == 0 {
		return nil, err
	}
	ids := make([]int64, len(books))
	for i, b := range books {
		ids[i] = b.folder.ID
	}
	fs, err := s.queryFolders(ctx, `WHERE f.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	byID := map[int64]Folder{}
	for _, f := range fs {
		byID[f.ID] = f
	}
	out := books[:0]
	for _, b := range books {
		if f, ok := byID[b.folder.ID]; ok {
			b.folder = f
			out = append(out, b)
		}
	}
	return out, nil
}

// ssBookRest: the chapters of the books from their current one on, by book.
func (s *Server) ssBookRest(ctx context.Context, books []bookInList) (map[int64][]Track, error) {
	ids := make([]int64, len(books))
	for i, b := range books {
		ids[i] = b.folder.ID
	}
	tracks, err := s.queryTracks(ctx, `JOIN unnest($1::bigint[]) WITH ORDINALITY AS q(id, ord) ON q.id = coalesce(p.id, f.id)
		WHERE f.id = ANY($1) OR (f.is_disc AND f.parent_id = ANY($1))
		ORDER BY q.ord, f.path, t.root_idx, t.file_sort, t.id LIMIT 50000`, ids)
	if err != nil {
		return nil, err
	}
	all := map[int64][]Track{}
	for _, t := range tracks {
		all[t.ReleaseID] = append(all[t.ReleaseID], t)
	}
	out := map[int64][]Track{}
	for _, b := range books {
		ts := all[b.folder.ID]
		for i, t := range ts {
			if t.ID == b.current {
				ts = ts[i:] // a chapter no longer there: the whole book
				break
			}
		}
		out[b.folder.ID] = ts
	}
	return out, nil
}

func ssBookPlaylistOf(b bookInList, tracks []Track, owner string) ssPlaylist {
	name := b.folder.Name
	if b.folder.Title != nil && *b.folder.Title != "" {
		name = *b.folder.Title
		if b.folder.Artist != nil && *b.folder.Artist != "" {
			name = *b.folder.Artist + " – " + name
		}
	}
	var ms int64
	for _, t := range tracks {
		if t.DurationMs != nil {
			ms += int64(*t.DurationMs)
		}
	}
	return ssPlaylist{ID: bookPlaylistID(b.folder.ID), Name: "▶ " + name, Owner: owner, SongCount: len(tracks),
		Duration: int((ms + 500) / 1000), Created: ssTime(b.at), Changed: ssTime(b.at), CoverArt: dirID(b.folder.ID),
		Comment: "audiobook in progress: from the current chapter on, follows the listening position"}
}

// ssBookPlaylists: the playlists of the audiobooks the user is in (for getPlaylists).
func (s *Server) ssBookPlaylists(ctx context.Context, u auth.User) ([]ssPlaylist, error) {
	books, err := s.ssBooksInProgress(ctx, u.ID, 0)
	if err != nil || len(books) == 0 {
		return nil, err
	}
	rest, err := s.ssBookRest(ctx, books)
	if err != nil {
		return nil, err
	}
	out := make([]ssPlaylist, 0, len(books))
	for _, b := range books {
		out = append(out, ssBookPlaylistOf(b, rest[b.folder.ID], u.Username))
	}
	return out, nil
}

// ssBookPlaylist: one audiobook playlist with its chapters (getPlaylist id=b<folder>).
func (s *Server) ssBookPlaylist(ctx context.Context, u auth.User, folder int64) (*ssResponse, error) {
	books, err := s.ssBooksInProgress(ctx, u.ID, folder)
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, ssNotFound // finished, reset or never started
	}
	rest, err := s.ssBookRest(ctx, books)
	if err != nil {
		return nil, err
	}
	tracks := rest[folder]
	sp := ssBookPlaylistOf(books[0], tracks, u.Username)
	sp.Entry = ssSongList(tracks)
	ids := make([]int64, len(tracks))
	for i, t := range tracks {
		ids[i] = t.ID
	}
	if err := s.ssStars(ctx, u.ID, nil, sp.Entry); err != nil {
		return nil, err
	}
	if err := s.ssBookmarkPositions(ctx, u.ID, ids, [][]ssChild{sp.Entry}); err != nil {
		return nil, err
	}
	return &ssResponse{Playlist: &sp}, nil
}

// ssNoBookPlaylist refuses a change of an audiobook playlist (the id is in param).
func ssNoBookPlaylist(r *http.Request, param string) error {
	if _, ok := bookPlaylistRef(r.Form.Get(param)); ok {
		return errBookPlaylist
	}
	return nil
}
