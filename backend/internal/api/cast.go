package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/cast"
)

// Casting: pafs controls the devices (internal/cast); the browser sends the queue and commands
// and follows the state through the live event stream (cast-devices, cast-status).

// castLibrary gives the cast sessions track data, stream URLs and the listening history.
type castLibrary struct{ s *Server }

func (l castLibrary) Tracks(ctx context.Context, ids []int64) (map[int64]cast.Track, error) {
	rows, err := l.s.pool.Query(ctx, `
		SELECT t.id, t.title, coalesce(t.artist, t.album_artist, ''), coalesce(p.name, f.name), coalesce(t.duration_ms, 0),
			t.format, coalesce(t.sample_rate, 0),
			-- the release shows its cover unless it is known to have none ('none'; '' = the online search failed)
			CASE WHEN coalesce(CASE WHEN p.id IS NULL THEN f.cover ELSE p.cover END, '?') NOT IN ('', 'none') THEN coalesce(p.id, f.id) ELSE 0 END
		FROM tracks t JOIN folders f ON f.id = t.folder_id LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id
		WHERE t.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]cast.Track, len(ids))
	for rows.Next() {
		var t cast.Track
		var format int16
		if err := rows.Scan(&t.ID, &t.Title, &t.Artist, &t.Album, &t.DurationMs, &format, &t.SampleRate, &t.CoverID); err != nil {
			return nil, err
		}
		t.Format = "mp3"
		if format == 2 {
			t.Format = "flac"
		}
		out[t.ID] = t
	}
	return out, rows.Err()
}

func (l castLibrary) StreamPath(ctx context.Context, trackID, userID int64) (string, error) {
	links, err := l.s.linkSigner(ctx, userID)
	if err != nil {
		return "", err
	}
	return links.stream(trackID), nil
}

func (l castLibrary) CoverPath(ctx context.Context, folderID, userID int64) (string, error) {
	links, err := l.s.linkSigner(ctx, userID)
	if err != nil {
		return "", err
	}
	return links.cover(folderID), nil
}

func (l castLibrary) RecordPlay(ctx context.Context, userID, trackID int64) {
	if _, err := l.s.insertPlay(ctx, userID, trackID); err != nil {
		slog.Error("cast: record play", "err", err)
	}
}

func (l castLibrary) SaveSession(ctx context.Context, v cast.SavedSession) error {
	if v.Queue == nil {
		tag, err := l.s.pool.Exec(ctx, `UPDATE cast_sessions SET user_id = $3, state = $4, updated_at = now() WHERE device_id = $1 AND sid = $2`,
			v.DeviceID, v.SID, v.UserID, v.State)
		if err == nil && tag.RowsAffected() == 0 {
			err = cast.ErrNotSaved
		}
		return err
	}
	_, err := l.s.pool.Exec(ctx, `
		INSERT INTO cast_sessions (device_id, sid, user_id, queue, state) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (device_id) DO UPDATE SET sid = $2, user_id = $3, queue = $4, state = $5, updated_at = now()`,
		v.DeviceID, v.SID, v.UserID, v.Queue, v.State)
	return err
}

func (l castLibrary) DropSession(ctx context.Context, deviceID, sid string) error {
	_, err := l.s.pool.Exec(ctx, `DELETE FROM cast_sessions WHERE device_id = $1 AND sid = $2`, deviceID, sid)
	return err
}

func (l castLibrary) SavedSessions(ctx context.Context) ([]cast.SavedSession, error) {
	rows, err := l.s.pool.Query(ctx, `SELECT device_id, sid, user_id, queue, state FROM cast_sessions`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[cast.SavedSession])
}

// StartCast starts the device discovery and picks up the sessions of before a restart; without it
// (PAFS_CAST=false) casting is off.
func (s *Server) StartCast(ctx context.Context) {
	if !s.cfg.Cast {
		return
	}
	_, port, err := net.SplitHostPort(s.cfg.ListenAddr)
	if err != nil || port == "" {
		port = "8080"
	}
	s.cast = cast.New(cast.Options{BaseURL: s.cfg.CastBaseURL, Port: port, Static: s.cfg.CastDevices, Discover: true, UPnP: s.cfg.CastUPnP}, castLibrary{s},
		func(st cast.Status) { s.chat.broadcastLAN("cast-status", st) },
		func(list []cast.Device) { s.chat.broadcastLAN("cast-devices", list) })
	s.cast.Restore(ctx)
	go s.cast.Run(ctx)
}

func (s *Server) castDevices(w http.ResponseWriter, r *http.Request) {
	if s.cast == nil {
		writeJSON(w, 200, map[string]any{"enabled": false, "devices": []cast.Device{}, "sessions": []cast.Status{}})
		return
	}
	if !s.castLocal(r) { // outside the server's network: its devices are none of the client's business
		writeJSON(w, 200, map[string]any{"enabled": true, "local": false, "devices": []cast.Device{}, "sessions": []cast.Status{}})
		return
	}
	writeJSON(w, 200, map[string]any{"enabled": true, "local": true, "devices": s.cast.Devices(), "sessions": s.cast.Sessions()})
}

func (s *Server) castOff(w http.ResponseWriter, r *http.Request) bool {
	if s.cast == nil {
		fail(w, http.StatusNotFound, "casting is off (PAFS_CAST)")
		return true
	}
	if !s.castLocal(r) {
		fail(w, http.StatusForbidden, "the devices of the server's network are for clients in it")
		return true
	}
	return false
}

// castLocal: the client is in the server's network (PAFS_CAST_CLIENTS, by default private, loopback and
// link-local addresses; behind a proxy it has to be in TRUSTED_PROXIES). Only such clients see and control
// the devices pafs found there; everybody else casts from the browser to the devices of their own network.
func (s *Server) castLocal(r *http.Request) bool {
	if s.unknownProxy(r) {
		return false
	}
	a, err := netip.ParseAddr(clientIP(r, s.cfg.TrustedProxies))
	if err != nil {
		return false
	}
	a = a.Unmap()
	if len(s.cfg.CastClients) == 0 {
		return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast()
	}
	for _, p := range s.cfg.CastClients {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func (s *Server) castRefresh(w http.ResponseWriter, r *http.Request) {
	if s.castOff(w, r) {
		return
	}
	s.cast.Refresh()
	writeJSON(w, 202, map[string]bool{"ok": true})
}

func castError(w http.ResponseWriter, r *http.Request, err error) {
	var busy cast.BusyError
	switch {
	case errors.As(err, &busy):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "busy": busy.Username})
	case errors.Is(err, cast.ErrNoDevice), errors.Is(err, cast.ErrNoSession), errors.Is(err, cast.ErrNoEntry):
		fail(w, http.StatusNotFound, err.Error())
	default:
		// the device refused or did not answer; the message says which
		fail(w, http.StatusBadGateway, err.Error())
	}
}

func (s *Server) castQueue(w http.ResponseWriter, r *http.Request) {
	if s.castOff(w, r) {
		return
	}
	var q cast.Queue
	if err := readJSON(r, &q); err != nil {
		fail(w, 400, "expected {items, current, positionMs, playing, repeat}")
		return
	}
	u := currentUser(r)
	err := s.cast.SetQueue(r.Context(), r.PathValue("dev"), cast.User{ID: u.ID, Name: u.Username}, q)
	if cast.IsInvalid(err) {
		fail(w, 400, err.Error())
		return
	}
	if err != nil {
		castError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// castJump plays another entry of the queue the device already has (next, previous, a click in the
// queue); 404 = send the queue instead.
func (s *Server) castJump(w http.ResponseWriter, r *http.Request) {
	if s.castOff(w, r) {
		return
	}
	var j cast.Jump
	if err := readJSON(r, &j); err != nil || j.UID == "" {
		fail(w, 400, "expected {uid, positionMs, playing}")
		return
	}
	u := currentUser(r)
	if err := s.cast.Jump(r.Context(), r.PathValue("dev"), cast.User{ID: u.ID, Name: u.Username}, j); err != nil {
		castError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) castControl(w http.ResponseWriter, r *http.Request) {
	if s.castOff(w, r) {
		return
	}
	var c cast.Command
	if r.ContentLength != 0 {
		if err := readJSON(r, &c); err != nil {
			fail(w, 400, "bad body")
			return
		}
	}
	c.Action = r.PathValue("action")
	switch c.Action {
	case "play", "pause", "seek", "volume":
	default:
		fail(w, 404, "unknown action")
		return
	}
	if err := s.cast.Control(r.Context(), r.PathValue("dev"), c); err != nil {
		castError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// castLink is what the browser hands a Cast device of its own network for one track: the device
// fetches audio and cover from the pafs address the browser uses, with signed links.
type castLink struct {
	TrackID     int64  `json:"trackId"`
	URL         string `json:"url"`   // path with ?st= token
	Cover       string `json:"cover"` // path with ?st= token; "" = no cover known
	ContentType string `json:"contentType"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	DurationMs  int64  `json:"durationMs"`
	Playable    bool   `json:"playable"` // false: a Cast device cannot play the file (FLAC above 96 kHz)
}

const maxCastLinks = 500

// castLinks signs the links for casting from the browser (any client, the devices are its own).
func (s *Server) castLinks(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Cast {
		fail(w, http.StatusNotFound, "casting is off (PAFS_CAST)")
		return
	}
	var req struct {
		Tracks []int64 `json:"tracks"`
	}
	if err := readJSON(r, &req); err != nil || len(req.Tracks) == 0 || len(req.Tracks) > maxCastLinks {
		fail(w, 400, fmt.Sprintf("expected {tracks: [1 to %d ids]}", maxCastLinks))
		return
	}
	lib := castLibrary{s}
	tracks, err := lib.Tracks(r.Context(), req.Tracks)
	if err != nil {
		serverError(w, r, err)
		return
	}
	links, err := s.linkSigner(r.Context(), currentUser(r).ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	out := make([]castLink, 0, len(req.Tracks))
	for _, id := range req.Tracks {
		t, ok := tracks[id]
		if !ok {
			continue // gone from the index: the browser skips it
		}
		l := castLink{TrackID: id, ContentType: "audio/mpeg", Title: t.Title, Artist: t.Artist, Album: t.Album, DurationMs: t.DurationMs, Playable: cast.CastPlays(t)}
		if t.Format == "flac" {
			l.ContentType = "audio/flac"
		}
		l.URL = links.stream(id)
		if t.CoverID != 0 {
			l.Cover = links.cover(t.CoverID)
		}
		out = append(out, l)
	}
	writeJSON(w, 200, out)
}

// castStop ends casting; the answer says where the device was, to go on in the browser.
func (s *Server) castStop(w http.ResponseWriter, r *http.Request) {
	if s.castOff(w, r) {
		return
	}
	st, err := s.cast.Stop(r.Context(), r.PathValue("dev"))
	if err != nil {
		castError(w, r, err)
		return
	}
	writeJSON(w, 200, st)
}
