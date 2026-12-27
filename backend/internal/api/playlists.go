package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Playlists belong to one user; another user's playlist is "not found". A static playlist
// (rules NULL) holds up to maxPlaylistTracks tracks in its order; a smart playlist holds the
// generator rules and draws its tracks anew on every play.

const maxPlaylistTracks = 5000

type Playlist struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Rules      *Rules    `json:"rules"`
	Tracks     int       `json:"tracks"`
	DurationMs int64     `json:"durationMs"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

var errPlaylistNotFound = errors.New("playlist not found")

const playlistCols = `p.id, p.name, p.rules, coalesce(c.n, 0), coalesce(c.d, 0), p.created_at, p.updated_at
	FROM playlists p LEFT JOIN LATERAL (SELECT count(*)::int AS n, sum(t.duration_ms)::bigint AS d
		FROM playlist_tracks pt JOIN tracks t ON t.id = pt.track_id WHERE pt.playlist_id = p.id) c ON p.rules IS NULL`

func scanPlaylist(row pgx.CollectableRow) (Playlist, error) {
	var p Playlist
	err := row.Scan(&p.ID, &p.Name, &p.Rules, &p.Tracks, &p.DurationMs, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

func (s *Server) playlist(ctx context.Context, uid, id int64) (Playlist, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+playlistCols+` WHERE p.id = $1 AND p.user_id = $2`, id, uid)
	if err != nil {
		return Playlist{}, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, scanPlaylist)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errPlaylistNotFound
	}
	return p, err
}

// playlistError answers the errors of the playlist handlers.
func playlistError(w http.ResponseWriter, r *http.Request, err error) {
	var pe *pgconn.PgError
	switch {
	case errors.Is(err, errPlaylistNotFound):
		fail(w, 404, err.Error())
	case errors.As(err, &pe) && pe.Code == "23505":
		fail(w, 409, "a playlist with this name exists")
	default:
		serverError(w, r, err)
	}
}

func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return "", errors.New("name must be 1 to 200 characters")
	}
	return name, nil
}

func rulesJSON(r *Rules) (any, error) {
	if r == nil {
		return nil, nil
	}
	if err := r.check(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(r)
	return string(b), err
}

func (s *Server) listPlaylists(w http.ResponseWriter, r *http.Request) {
	uid := currentUser(r).ID
	c, has, err := readCursor(r)
	if err != nil {
		fail(w, 400, "bad cursor")
		return
	}
	n := limit(r, 200, 1000)
	var rows pgx.Rows
	if has {
		rows, err = s.pool.Query(r.Context(), `SELECT `+playlistCols+` WHERE p.user_id = $1 AND (p.updated_at, p.id) < ($2, $3)
			ORDER BY p.updated_at DESC, p.id DESC LIMIT $4`, uid, c.T, c.I, n+1)
	} else {
		rows, err = s.pool.Query(r.Context(), `SELECT `+playlistCols+` WHERE p.user_id = $1
			ORDER BY p.updated_at DESC, p.id DESC LIMIT $2`, uid, n+1)
	}
	var items []Playlist
	if err == nil {
		items, err = pgx.CollectRows(rows, scanPlaylist)
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, page(items, n, func(p Playlist) cursor { return cursor{T: p.UpdatedAt, I: p.ID} }))
}

func (s *Server) getPlaylist(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	p, err := s.playlist(r.Context(), currentUser(r).ID, id)
	if err != nil {
		playlistError(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

// createPlaylist: {name, rules} makes a smart playlist, {name, trackIds} a static one.
func (s *Server) createPlaylist(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string  `json:"name"`
		Rules    *Rules  `json:"rules"`
		TrackIDs []int64 `json:"trackIds"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "expected {name, rules} or {name, trackIds}")
		return
	}
	name, err := checkName(req.Name)
	if err == nil && req.Rules != nil && len(req.TrackIDs) > 0 {
		err = errors.New("a smart playlist has no tracks")
	}
	if err == nil && len(req.TrackIDs) > maxPlaylistTracks {
		err = fmt.Errorf("a playlist holds at most %d tracks", maxPlaylistTracks)
	}
	var rules any
	if err == nil {
		rules, err = rulesJSON(req.Rules)
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	uid := currentUser(r).ID
	var id int64
	err = pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `INSERT INTO playlists (user_id, name, rules) VALUES ($1, $2, $3::jsonb) RETURNING id`,
			uid, name, rules).Scan(&id); err != nil {
			return err
		}
		return insertPlaylistTracks(r.Context(), tx, id, 0, req.TrackIDs)
	})
	if err != nil {
		playlistError(w, r, err)
		return
	}
	p, err := s.playlist(r.Context(), uid, id)
	if err != nil {
		playlistError(w, r, err)
		return
	}
	writeJSON(w, 201, p)
}

// insertPlaylistTracks adds the tracks from position from on, in their order; ids that are no
// (longer) in the index are left out.
func insertPlaylistTracks(ctx context.Context, tx pgx.Tx, id int64, from int, trackIDs []int64) error {
	if len(trackIDs) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO playlist_tracks (playlist_id, position, track_id)
		SELECT $1, $3 + (row_number() OVER (ORDER BY q.ord))::int - 1, q.id
		FROM unnest($2::bigint[]) WITH ORDINALITY AS q(id, ord) JOIN tracks t ON t.id = q.id`, id, trackIDs, from)
	return err
}

// updatePlaylist renames a playlist and/or changes the rules of a smart one.
func (s *Server) updatePlaylist(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	var req struct {
		Name  *string `json:"name"`
		Rules *Rules  `json:"rules"`
	}
	if !ok || readJSON(r, &req) != nil {
		fail(w, 400, "expected {name?, rules?}")
		return
	}
	uid := currentUser(r).ID
	p, err := s.playlist(r.Context(), uid, id)
	if err != nil {
		playlistError(w, r, err)
		return
	}
	name := p.Name
	if req.Name != nil {
		name, err = checkName(*req.Name)
	}
	if err == nil && req.Rules != nil && p.Rules == nil {
		err = errors.New("a static playlist has no rules")
	}
	rules, _ := rulesJSON(p.Rules)
	if err == nil && req.Rules != nil {
		rules, err = rulesJSON(req.Rules)
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if _, err := s.pool.Exec(r.Context(), `UPDATE playlists SET name = $3, rules = $4::jsonb, updated_at = now()
		WHERE id = $1 AND user_id = $2`, id, uid, name, rules); err != nil {
		playlistError(w, r, err)
		return
	}
	if p, err = s.playlist(r.Context(), uid, id); err != nil {
		playlistError(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) deletePlaylist(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	tag, err := s.pool.Exec(r.Context(), `DELETE FROM playlists WHERE id = $1 AND user_id = $2`, id, currentUser(r).ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		fail(w, 404, errPlaylistNotFound.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// playlistTracks lists the tracks of a static playlist in their order (keyset on the position).
func (s *Server) playlistTracks(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	c, has, err := readCursor(r)
	if !ok || err != nil {
		fail(w, 400, "bad request")
		return
	}
	if _, err := s.playlist(r.Context(), currentUser(r).ID, id); err != nil {
		playlistError(w, r, err)
		return
	}
	n := limit(r, maxPlaylistTracks, maxPlaylistTracks)
	after := int64(-1)
	if has {
		after = c.I
	}
	rows, err := s.pool.Query(r.Context(), `SELECT `+trackCols+`, pt.position`+trackFrom+`
		JOIN playlist_tracks pt ON pt.track_id = t.id WHERE pt.playlist_id = $1 AND pt.position > $2
		ORDER BY pt.position LIMIT $3`, id, after, n+1)
	var items []Track
	if err == nil {
		items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Track, error) {
			var t Track
			err := row.Scan(append(trackDest(&t), &t.pos)...)
			return t, err
		})
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, page(items, n, func(t Track) cursor { return cursor{I: t.pos} }))
}

// setPlaylistTracks replaces the tracks of a static playlist ({trackIds}: also to remove and
// reorder) or appends to them ({trackIds, append: true}).
func (s *Server) setPlaylistTracks(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	var req struct {
		TrackIDs []int64 `json:"trackIds"`
		Append   bool    `json:"append"`
	}
	if !ok || readJSON(r, &req) != nil || len(req.TrackIDs) > maxPlaylistTracks {
		fail(w, 400, fmt.Sprintf("expected {trackIds, append?} with at most %d tracks", maxPlaylistTracks))
		return
	}
	uid := currentUser(r).ID
	errFull := fmt.Errorf("a playlist holds at most %d tracks", maxPlaylistTracks)
	errSmart := errors.New("a smart playlist has no tracks")
	err := pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		var smart bool
		err := tx.QueryRow(r.Context(), `SELECT rules IS NOT NULL FROM playlists WHERE id = $1 AND user_id = $2 FOR UPDATE`,
			id, uid).Scan(&smart)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return errPlaylistNotFound
		case err != nil:
			return err
		case smart:
			return errSmart
		}
		from := 0
		if req.Append {
			var count int
			if err := tx.QueryRow(r.Context(), `SELECT count(*), coalesce(max(position) + 1, 0) FROM playlist_tracks
				WHERE playlist_id = $1`, id).Scan(&count, &from); err != nil {
				return err
			}
			if count+len(req.TrackIDs) > maxPlaylistTracks {
				return errFull
			}
		} else if _, err := tx.Exec(r.Context(), `DELETE FROM playlist_tracks WHERE playlist_id = $1`, id); err != nil {
			return err
		}
		if err := insertPlaylistTracks(r.Context(), tx, id, from, req.TrackIDs); err != nil {
			return err
		}
		_, err = tx.Exec(r.Context(), `UPDATE playlists SET updated_at = now() WHERE id = $1`, id)
		return err
	})
	if errors.Is(err, errFull) || errors.Is(err, errSmart) {
		fail(w, 400, err.Error())
		return
	}
	if err != nil {
		playlistError(w, r, err)
		return
	}
	p, err := s.playlist(r.Context(), uid, id)
	if err != nil {
		playlistError(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

// drawPlaylist runs the rules of a smart playlist: a fresh random draw every time, with the tracks
// to play (in mode releases those of the drawn releases).
func (s *Server) drawPlaylist(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	p, err := s.playlist(r.Context(), currentUser(r).ID, id)
	if err != nil {
		playlistError(w, r, err)
		return
	}
	if p.Rules == nil {
		fail(w, 400, "a static playlist has no rules")
		return
	}
	if err := p.Rules.check(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	d, err := s.draw(r.Context(), *p.Rules)
	if err == nil && len(d.Releases) > 0 { // a smart playlist plays tracks: those of the drawn releases
		ids := make([]int64, len(d.Releases))
		for i, f := range d.Releases {
			ids[i] = f.ID
		}
		d.Tracks, err = s.releaseTracks(r.Context(), ids)
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, d)
}
