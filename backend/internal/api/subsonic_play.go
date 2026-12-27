package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/auth"
)

// Subsonic step 3: what the apps play shows up in the online list of pafs (and getNowPlaying
// lists the web players too), and the play queue an app saves can be picked up on another device.

type ssNowPlaying struct {
	Entry []ssNowPlayingEntry `xml:"entry" json:"entry"`
}

type ssNowPlayingEntry struct {
	ssChild
	Username   string `xml:"username,attr" json:"username"`
	MinutesAgo int    `xml:"minutesAgo,attr" json:"minutesAgo"`
	PlayerID   int    `xml:"playerId,attr" json:"playerId"`
	PlayerName string `xml:"playerName,attr,omitempty" json:"playerName,omitempty"`
}

type ssPlayQueue struct {
	Current   string    `xml:"current,attr,omitempty" json:"current,omitempty"`
	Position  int64     `xml:"position,attr" json:"position"`
	Username  string    `xml:"username,attr" json:"username"`
	Changed   string    `xml:"changed,attr" json:"changed"`
	ChangedBy string    `xml:"changedBy,attr" json:"changedBy"`
	Entry     []ssChild `xml:"entry" json:"entry,omitempty"`
}

// ssClient is the app's name (parameter c), as it is shown.
func ssClient(r *http.Request) string {
	if c := truncRunes(cleanBody(r.Form.Get("c")), 80); c != "" {
		return c
	}
	return "subsonic app"
}

// ssNowPlaying: an app started a track (scrobble with submission=false).
func (s *Server) ssNowPlaying(r *http.Request, u auth.User, v string) (*ssResponse, error) {
	id, ok := ssID(v, 't')
	if !ok {
		return nil, ssParamError("id")
	}
	client := ssClient(r)
	np := &NowPlaying{TrackID: id, Playing: true, Device: client}
	if err := s.nowPlayingTrack(r.Context(), np); errors.Is(err, pgx.ErrNoRows) {
		return nil, ssNotFound
	} else if err != nil {
		return nil, err
	}
	s.chat.setAppPlaying(u, client, np) // too many reports: this one is not shown, the app need not know
	// a chapter of an audiobook: the book is now at this track
	if _, err := s.saveProgress(r.Context(), u.ID, id, 0, false, progressStarted, client); err != nil {
		return nil, err
	}
	return &ssResponse{}, nil
}

// ssGetNowPlaying: what everybody online plays right now, in pafs and in apps.
func (s *Server) ssGetNowPlaying(_ http.ResponseWriter, r *http.Request, _ auth.User) (*ssResponse, error) {
	list := s.chat.playing()
	ids := make([]int64, len(list))
	for i, p := range list {
		ids[i] = p.np.TrackID
	}
	res := &ssNowPlaying{Entry: []ssNowPlayingEntry{}}
	if len(ids) > 0 {
		tracks, err := s.queryTracks(r.Context(), `WHERE t.id = ANY($1)`, ids)
		if err != nil {
			return nil, err
		}
		byID := map[int64]Track{}
		for _, t := range tracks {
			byID[t.ID] = t
		}
		for i, p := range list {
			t, ok := byID[p.np.TrackID]
			if !ok {
				continue
			}
			name := p.np.Device
			if name == "" {
				name = "pafs"
			}
			res.Entry = append(res.Entry, ssNowPlayingEntry{ssChild: ssSong(t), Username: p.user,
				MinutesAgo: int(time.Since(p.np.at).Minutes()), PlayerID: i + 1, PlayerName: name})
		}
	}
	return &ssResponse{NowPlaying: res}, nil
}

// ssSavePlayQueue keeps the app's queue (id: the tracks in order, current, position in ms); without
// ids the saved queue is removed.
func (s *Server) ssSavePlayQueue(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	ids, err := ssTrackIDs(r.Form["id"])
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		_, err := s.pool.Exec(r.Context(), `DELETE FROM play_queues WHERE user_id = $1`, u.ID)
		return &ssResponse{}, err
	}
	var current *int64
	if v := r.Form.Get("current"); v != "" {
		id, ok := ssID(v, 't')
		if !ok {
			return nil, ssParamError("current")
		}
		current = &id
	}
	pos, _ := strconv.ParseInt(r.Form.Get("position"), 10, 64)
	_, err = s.pool.Exec(r.Context(), `INSERT INTO play_queues (user_id, track_ids, current_id, position_ms, changed_at, changed_by)
		VALUES ($1, $2, $3, $4, now(), $5)
		ON CONFLICT (user_id) DO UPDATE SET track_ids = $2, current_id = $3, position_ms = $4, changed_at = now(), changed_by = $5`,
		u.ID, ids, current, max(pos, 0), ssClient(r))
	if err == nil && current != nil {
		// the current track is a chapter of an audiobook: its exact position
		_, err = s.saveProgress(r.Context(), u.ID, *current, max(pos, 0), false, progressExact, ssClient(r))
	}
	return &ssResponse{}, err
}

// ssGetPlayQueue: the saved queue (tracks gone since are left out); none saved, no playQueue.
func (s *Server) ssGetPlayQueue(_ http.ResponseWriter, r *http.Request, u auth.User) (*ssResponse, error) {
	var ids []int64
	var current *int64
	q := ssPlayQueue{Username: u.Username}
	var changed time.Time
	err := s.pool.QueryRow(r.Context(), `SELECT track_ids, current_id, position_ms, changed_at, changed_by FROM play_queues WHERE user_id = $1`,
		u.ID).Scan(&ids, &current, &q.Position, &changed, &q.ChangedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return &ssResponse{}, nil
	}
	if err != nil {
		return nil, err
	}
	tracks, err := s.queryTracks(r.Context(), `JOIN unnest($1::bigint[]) WITH ORDINALITY q(id, n) ON q.id = t.id ORDER BY q.n`, ids)
	if err != nil {
		return nil, err
	}
	q.Changed, q.Entry = ssTime(changed), ssSongList(tracks)
	if current != nil {
		q.Current = trackID(*current)
	}
	if err := s.ssStars(r.Context(), u.ID, nil, q.Entry); err != nil {
		return nil, err
	}
	return &ssResponse{PlayQueue: &q}, nil
}
