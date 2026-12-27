package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/auth"
)

// Subsonic step 4: audiobooks. The bookmarks of the apps are the listening positions of pafs
// (audiobook_progress): one bookmark per audiobook the user is in, on its current chapter track,
// with the position in ms. So a book started in the web player goes on in an app and back.
//
//   - getBookmarks lists them, createBookmark stores one (id = a track of an audiobook; bookmarks
//     of music tracks are accepted and not kept).
//   - deleteBookmark only goes back to the start of that chapter: some apps delete the bookmark of
//     a track when it has played through, which must not throw away the place in the book.
//   - savePlayQueue (current + position) and scrobble move the position too (subsonic_play.go,
//     ssScrobble), and the songs of every response carry bookmarkPosition on the current chapter.

type ssBookmarks struct {
	Bookmark []ssBookmark `xml:"bookmark" json:"bookmark,omitempty"`
}

type ssBookmark struct {
	Position int64   `xml:"position,attr" json:"position"`
	Username string  `xml:"username,attr" json:"username"`
	Comment  string  `xml:"comment,attr,omitempty" json:"comment,omitempty"`
	Created  string  `xml:"created,attr" json:"created"`
	Changed  string  `xml:"changed,attr" json:"changed"`
	Entry    ssChild `xml:"entry" json:"entry"`
}

// ssGetBookmarks: the audiobooks the user is in the middle of, last listened first.
func (s *Server) ssGetBookmarks(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	ctx := r.Context()
	rows, err := s.pool.Query(ctx, `SELECT ap.track_id, ap.position_ms, ap.updated_at FROM audiobook_progress ap
		JOIN folders f ON f.id = ap.folder_id
		WHERE ap.user_id = $1 AND ap.track_id IS NOT NULL AND `+bookInProgress+` AND f.is_release AND `+audiobookOnly+`
		ORDER BY ap.updated_at DESC LIMIT 1000`, u.ID)
	if err != nil {
		return nil, err
	}
	type mark struct {
		track, pos int64
		at         time.Time
	}
	var marks []mark
	var m mark
	if _, err := pgx.ForEachRow(rows, []any{&m.track, &m.pos, &m.at}, func() error {
		marks = append(marks, m)
		return nil
	}); err != nil {
		return nil, err
	}
	res := &ssBookmarks{}
	if len(marks) == 0 {
		return &ssResponse{Bookmarks: res}, nil
	}
	ids := make([]int64, len(marks))
	for i, m := range marks {
		ids[i] = m.track
	}
	tracks, err := s.queryTracks(ctx, `WHERE t.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	songs := ssSongList(tracks)
	if err := s.ssStars(ctx, u.ID, nil, songs); err != nil {
		return nil, err
	}
	byID := map[string]ssChild{}
	for _, c := range songs {
		byID[c.ID] = c
	}
	for _, m := range marks {
		if c, ok := byID[trackID(m.track)]; ok {
			res.Bookmark = append(res.Bookmark, ssBookmark{Position: m.pos, Username: u.Username, Created: ssTime(m.at), Changed: ssTime(m.at), Entry: c})
		}
	}
	return &ssResponse{Bookmarks: res}, nil
}

// ssCreateBookmark: id (a track) and position (ms). A track of an audiobook moves the book there;
// any other track is answered ok and not kept (pafs has no bookmarks for music).
func (s *Server) ssCreateBookmark(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	id, ok := ssID(r.Form.Get("id"), 't')
	if !ok {
		return nil, ssParamError("id")
	}
	pos, err := strconv.ParseInt(r.Form.Get("position"), 10, 64)
	if err != nil || pos < 0 {
		return nil, ssParamError("position")
	}
	_, err = s.saveProgress(r.Context(), u.ID, id, pos, false, progressExact, ssClient(r))
	return &ssResponse{}, err
}

// ssDeleteBookmark: the bookmark of the current chapter goes back to its start; the book keeps its
// place (see above). To forget a book: reset it in pafs.
func (s *Server) ssDeleteBookmark(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	id, ok := ssID(r.Form.Get("id"), 't')
	if !ok {
		return nil, ssParamError("id")
	}
	_, err := s.saveProgress(r.Context(), u.ID, id, 0, false, progressRewind, ssClient(r))
	return &ssResponse{}, err
}

// ssBookmarkPositions sets bookmarkPosition on the songs that are the current chapter of an
// audiobook the user is in, so an app that opens the album or dir knows where to go on.
func (s *Server) ssBookmarkPositions(ctx context.Context, uid int64, tracks []int64, children [][]ssChild) error {
	if len(tracks) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx, `SELECT ap.track_id, ap.position_ms FROM audiobook_progress ap
		WHERE ap.user_id = $1 AND ap.track_id = ANY($2) AND NOT ap.is_finished AND ap.position_ms > 0`, uid, tracks)
	if err != nil {
		return err
	}
	pos := map[string]int64{}
	var id, ms int64
	if _, err := pgx.ForEachRow(rows, []any{&id, &ms}, func() error {
		pos[trackID(id)] = ms
		return nil
	}); err != nil || len(pos) == 0 {
		return err
	}
	for _, cs := range children {
		for i := range cs {
			if !cs[i].IsDir {
				cs[i].BookmarkPosition = pos[cs[i].ID]
			}
		}
	}
	return nil
}
