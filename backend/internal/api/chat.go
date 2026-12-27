package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/auth"
)

// Chat wall and "who is online". Every open tab holds one Server-Sent Events stream; a user is
// online while at least one of their streams is open (plus a short grace period, so a reload or
// a network change does not make them flicker). A Subsonic app that reports what it plays keeps
// its user online too, for as long as the track runs. Messages are kept in the database.

const (
	chatKeep      = 1000             // newest messages kept
	chatMaxRunes  = 1000             // per message
	chatGrace     = 20 * time.Second // offline only after this long without a stream
	chatPing      = 25 * time.Second // keeps proxies from closing an idle stream
	chatBurst     = 5                // messages per chatBurstWindow and user
	chatBurstWind = 10 * time.Second
	appGrace      = 30 * time.Second // an app's now playing is shown this long after the track should have ended
)

type ChatMessage struct {
	ID        int64     `json:"id"`
	UserID    *int64    `json:"userId"`
	Username  string    `json:"username"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
}

type OnlineUser struct {
	ID         int64       `json:"id"`
	Username   string      `json:"username"`
	Since      time.Time   `json:"since"`
	NowPlaying *NowPlaying `json:"nowPlaying,omitempty"`
}

// NowPlaying is what an online user listens to. The player only reports a track id and the
// position; names come from the database.
type NowPlaying struct {
	TrackID    int64   `json:"trackId"`
	Title      string  `json:"title"`
	Artist     *string `json:"artist"`
	ReleaseID  int64   `json:"releaseId"`
	Release    string  `json:"release"`
	DurationMs int64   `json:"durationMs"`
	Playing    bool    `json:"playing"`
	PositionMs int64   `json:"positionMs"`       // at the moment the event is sent
	Device     string  `json:"device,omitempty"` // cast device or Subsonic app it plays on

	at    time.Time // when PositionMs was reported
	until time.Time // Subsonic apps: shown until then (they do not report pause or stop)
}

type chatEvent struct {
	name string
	data []byte
}

type chatSub struct {
	user auth.User
	tab  string // browser tab (its now-playing report goes away with its stream)
	lan  bool   // from the server's network: gets the events of its cast devices
	ch   chan chatEvent
}

type presence struct {
	name    string
	since   time.Time
	streams int
	leave   *time.Timer
	np      map[string]*NowPlaying // per browser tab: a user can listen on the phone with the desktop tab paused
	apps    map[string]*NowPlaying // per Subsonic app (its client name); keeps the user online while it plays
	npSent  []time.Time            // recent now-playing reports (flood limit)
}

// current is what to show for a user: the tab or app that is playing (the latest report wins),
// else the latest report of any tab.
func (p *presence) current() *NowPlaying {
	var best *NowPlaying
	for _, m := range []map[string]*NowPlaying{p.np, p.apps} {
		for _, np := range m {
			if best == nil || (np.Playing && !best.Playing) || (np.Playing == best.Playing && np.at.After(best.at)) {
				best = np
			}
		}
	}
	return best
}

// flooded: too many now-playing reports; else the report is counted. h.mu held.
func (p *presence) flooded(now time.Time) bool {
	p.npSent = slices.DeleteFunc(p.npSent, func(t time.Time) bool { return now.Sub(t) > 10*time.Second })
	if len(p.npSent) >= 20 {
		return true
	}
	p.npSent = append(p.npSent, now)
	return false
}

// tabID reads the browser tab id a client sends with its stream and its reports (bounded).
func tabID(r *http.Request) string {
	t := r.URL.Query().Get("tab")
	if len(t) > 64 {
		t = t[:64]
	}
	return t
}

type chatHub struct {
	mu     sync.Mutex
	subs   map[*chatSub]struct{}
	online map[int64]*presence
	sent   map[int64][]time.Time // recent posts per user (flood limit)
	done   chan struct{}
	closed bool
}

func newChatHub() *chatHub {
	return &chatHub{subs: map[*chatSub]struct{}{}, online: map[int64]*presence{}, sent: map[int64][]time.Time{}, done: make(chan struct{})}
}

// close ends all streams (server shutdown would otherwise wait for them).
func (h *chatHub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.closed = true
		close(h.done)
	}
}

func (h *chatHub) join(u auth.User, tab string, lan bool) *chatSub {
	sub := &chatSub{user: u, tab: tab, lan: lan, ch: make(chan chatEvent, 64)}
	h.mu.Lock()
	h.subs[sub] = struct{}{}
	p := h.online[u.ID]
	changed := p == nil
	if p == nil {
		p = &presence{name: u.Username, since: time.Now(), np: map[string]*NowPlaying{}}
		h.online[u.ID] = p
	}
	if p.leave != nil {
		p.leave.Stop()
		p.leave = nil
	}
	p.streams++
	h.mu.Unlock()
	if changed {
		h.broadcastPresence()
	} else {
		h.sendTo(sub, "presence", h.snapshot())
	}
	return sub
}

func (h *chatHub) leave(sub *chatSub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, sub)
	id := sub.user.ID
	p := h.online[id]
	if p == nil {
		return
	}
	if p.streams--; p.streams > 0 {
		// another tab stays: this tab's report goes now (it reports again if it reconnects)
		if _, had := p.np[sub.tab]; had && sub.tab != "" && !h.tabOpen(id, sub.tab) {
			delete(p.np, sub.tab)
			go h.broadcastPresence()
		}
		return
	}
	p.leave = time.AfterFunc(chatGrace, func() {
		h.mu.Lock()
		if q := h.online[id]; q == p && q.streams == 0 {
			q.leave = nil
			if len(q.apps) == 0 { // else the user stays online until the apps' reports run out
				delete(h.online, id)
			}
		}
		h.mu.Unlock()
		h.broadcastPresence()
	})
}

// tabOpen: the tab already has a newer stream (it reconnected before the old one ended). h.mu held.
func (h *chatHub) tabOpen(userID int64, tab string) bool {
	for s := range h.subs {
		if s.user.ID == userID && s.tab == tab {
			return true
		}
	}
	return false
}

func (h *chatHub) snapshot() []OnlineUser {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := make([]OnlineUser, 0, len(h.online))
	for id, p := range h.online {
		u := OnlineUser{ID: id, Username: p.name, Since: p.since}
		if cur := p.current(); cur != nil {
			np := *cur
			if np.Playing { // move the position on to now
				np.PositionMs += time.Since(np.at).Milliseconds()
				if np.DurationMs > 0 {
					np.PositionMs = min(np.PositionMs, np.DurationMs)
				}
			}
			u.NowPlaying = &np
		}
		list = append(list, u)
	}
	slices.SortFunc(list, func(a, b OnlineUser) int {
		return strings.Compare(strings.ToLower(a.Username), strings.ToLower(b.Username))
	})
	return list
}

func (h *chatHub) broadcastPresence() { h.broadcast("presence", h.snapshot()) }

// setNowPlaying stores what a user plays in one browser tab (nil = nothing / not shared). Only
// for users with an open stream; the player reports again when its stream reconnects. False =
// too many reports.
func (h *chatHub) setNowPlaying(userID int64, tab string, np *NowPlaying) bool {
	h.mu.Lock()
	p := h.online[userID]
	if p == nil {
		h.mu.Unlock()
		return true
	}
	now := time.Now()
	if p.flooded(now) {
		h.mu.Unlock()
		return false
	}
	if np != nil {
		np.at = now
		p.np[tab] = np
	} else {
		delete(p.np, tab)
	}
	h.mu.Unlock()
	h.broadcastPresence()
	return true
}

// setAppPlaying shows what a Subsonic app (client name) plays: the user is online while it does.
// Apps report a track when it starts, not a pause or a stop, so the report is shown for the rest
// of the track and appGrace more. False = too many reports.
func (h *chatHub) setAppPlaying(u auth.User, client string, np *NowPlaying) bool {
	h.mu.Lock()
	p := h.online[u.ID]
	if p == nil {
		p = &presence{name: u.Username, since: time.Now(), np: map[string]*NowPlaying{}}
		h.online[u.ID] = p
	}
	now := time.Now()
	if p.flooded(now) {
		h.mu.Unlock()
		return false
	}
	ttl := appGrace
	if np.DurationMs > 0 {
		ttl += time.Duration(np.DurationMs-np.PositionMs) * time.Millisecond
	}
	np.at, np.until = now, now.Add(ttl)
	if p.apps == nil {
		p.apps = map[string]*NowPlaying{}
	}
	p.apps[client] = np
	h.mu.Unlock()
	time.AfterFunc(ttl, func() { h.expireApps(u.ID) })
	h.broadcastPresence()
	return true
}

// expireApps removes the app reports that ran out; a user without an open stream goes offline
// with the last one.
func (h *chatHub) expireApps(userID int64) {
	h.mu.Lock()
	p := h.online[userID]
	changed := false
	if p != nil {
		now := time.Now()
		for c, np := range p.apps {
			if !now.Before(np.until) {
				delete(p.apps, c)
				changed = true
			}
		}
		if p.streams == 0 && p.leave == nil && len(p.apps) == 0 {
			delete(h.online, userID)
			changed = true
		}
	}
	h.mu.Unlock()
	if changed {
		h.broadcastPresence()
	}
}

// playing: every report of every user that is playing now (tabs and apps), for getNowPlaying.
func (h *chatHub) playing() []userPlaying {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []userPlaying
	for _, p := range h.online {
		for _, m := range []map[string]*NowPlaying{p.np, p.apps} {
			for _, np := range m {
				if np.Playing {
					out = append(out, userPlaying{p.name, *np})
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b userPlaying) int { return b.np.at.Compare(a.np.at) })
	return out
}

type userPlaying struct {
	user string
	np   NowPlaying
}

func (h *chatHub) broadcast(name string, v any) { h.send(name, v, false) }

// broadcastLAN reaches the streams from the server's network only (its cast devices and what they play).
func (h *chatHub) broadcastLAN(name string, v any) { h.send(name, v, true) }

func (h *chatHub) send(name string, v any, lanOnly bool) {
	data, _ := json.Marshal(v)
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		if lanOnly && !sub.lan {
			continue
		}
		select {
		case sub.ch <- chatEvent{name, data}:
		default: // a stuck client misses the event; it reloads the history when it reconnects
		}
	}
}

func (h *chatHub) sendTo(sub *chatSub, name string, v any) {
	data, _ := json.Marshal(v)
	select {
	case sub.ch <- chatEvent{name, data}:
	default:
	}
}

// allow is a small flood limit per user.
func (h *chatHub) allow(userID int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	recent := slices.DeleteFunc(h.sent[userID], func(t time.Time) bool { return now.Sub(t) > chatBurstWind })
	if len(recent) >= chatBurst {
		h.sent[userID] = recent
		return false
	}
	h.sent[userID] = append(recent, now)
	return true
}

// Close ends open live streams; call it before http.Server.Shutdown.
func (s *Server) Close() { s.chat.close() }

func (s *Server) chatEvents(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx: do not buffer the stream
	w.WriteHeader(http.StatusOK)

	sub := s.chat.join(u, tabID(r), s.castLocal(r))
	defer s.chat.leave(sub)
	fmt.Fprint(w, "retry: 3000\n\n")
	if rc.Flush() != nil {
		return
	}
	ping := time.NewTicker(chatPing)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.chat.done:
			return
		case <-ping.C:
			// the session may have ended (logout elsewhere, user deleted)
			if s.cfg.AuthMode != "none" {
				c, err := r.Cookie(cookieName)
				if err != nil {
					return
				}
				if cur, _, err := s.auth.UserByToken(r.Context(), c.Value); err == nil && cur.ID == 0 {
					return
				}
			}
			fmt.Fprint(w, ": ping\n\n")
		case ev := <-sub.ch:
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.name, ev.data)
		}
		if rc.Flush() != nil {
			return
		}
	}
}

func (s *Server) chatMessages(w http.ResponseWriter, r *http.Request) {
	n := limit(r, 50, 200)
	before := int64(1) << 62
	if v := r.URL.Query().Get("before"); v != "" {
		if _, err := fmt.Sscan(v, &before); err != nil {
			fail(w, 400, "bad before")
			return
		}
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT id, user_id, username, body, created_at FROM chat_messages
		WHERE id < $1 ORDER BY id DESC LIMIT $2`, before, n)
	if err != nil {
		serverError(w, r, err)
		return
	}
	msgs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ChatMessage])
	if err != nil {
		serverError(w, r, err)
		return
	}
	slices.Reverse(msgs)
	if msgs == nil {
		msgs = []ChatMessage{}
	}
	writeJSON(w, 200, msgs)
}

// cleanBody trims, drops control characters (newlines and tabs stay) and limits blank lines.
func cleanBody(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\r' {
			return -1
		}
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(s)
}

func (s *Server) postChatMessage(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		Body string `json:"body"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "expected {body}")
		return
	}
	body := cleanBody(req.Body)
	if body == "" || utf8.RuneCountInString(body) > chatMaxRunes {
		fail(w, 400, fmt.Sprintf("a message has 1-%d characters", chatMaxRunes))
		return
	}
	if !s.chat.allow(u.ID) {
		fail(w, http.StatusTooManyRequests, "too many messages, wait a moment")
		return
	}
	m := ChatMessage{UserID: &u.ID, Username: u.Username, Body: body}
	err := s.pool.QueryRow(r.Context(), `
		INSERT INTO chat_messages (user_id, username, body) VALUES ($1, $2, $3) RETURNING id, created_at`,
		u.ID, u.Username, body).Scan(&m.ID, &m.CreatedAt)
	if err != nil {
		serverError(w, r, err)
		return
	}
	// keep the newest chatKeep (the bound is computed here: "$1 - $2" has no type in SQL)
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM chat_messages WHERE id <= $1`, m.ID-chatKeep); err != nil {
		slog.Warn("chat: old messages not removed", "err", err)
	}
	s.chat.broadcast("message", m)
	writeJSON(w, 201, m)
}

func (s *Server) deleteChatMessage(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	tag, err := s.pool.Exec(r.Context(), `DELETE FROM chat_messages WHERE id = $1 AND (user_id = $2 OR $3)`, id, u.ID, u.IsAdmin)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		fail(w, 404, "message not found or not yours")
		return
	}
	s.chat.broadcast("delete", map[string]int64{"id": id})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) clearChatMessages(w http.ResponseWriter, r *http.Request) {
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM chat_messages`); err != nil {
		serverError(w, r, err)
		return
	}
	s.chat.broadcast("clear", map[string]bool{"ok": true})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) chatOnline(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.chat.snapshot())
}

func (s *Server) postNowPlaying(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		TrackID    *int64 `json:"trackId"`
		Playing    bool   `json:"playing"`
		PositionMs int64  `json:"positionMs"`
		Device     string `json:"device"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "expected {trackId, playing, positionMs}")
		return
	}
	var np *NowPlaying
	if req.TrackID != nil {
		np = &NowPlaying{TrackID: *req.TrackID, Playing: req.Playing, PositionMs: max(req.PositionMs, 0), Device: truncRunes(cleanBody(req.Device), 80)}
		err := s.nowPlayingTrack(r.Context(), np)
		if errors.Is(err, pgx.ErrNoRows) {
			fail(w, 404, "track not found")
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
	}
	if !s.chat.setNowPlaying(u.ID, tabID(r), np) {
		fail(w, http.StatusTooManyRequests, "too many updates")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// nowPlayingTrack fills in the names of np.TrackID from the database.
func (s *Server) nowPlayingTrack(ctx context.Context, np *NowPlaying) error {
	err := s.pool.QueryRow(ctx, `
		SELECT t.title, t.artist, coalesce(p.id, f.id), coalesce(p.name, f.name), coalesce(t.duration_ms, 0)
		FROM tracks t JOIN folders f ON f.id = t.folder_id LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id
		WHERE t.id = $1`, np.TrackID).Scan(&np.Title, &np.Artist, &np.ReleaseID, &np.Release, &np.DurationMs)
	if err == nil && np.DurationMs > 0 {
		np.PositionMs = min(np.PositionMs, np.DurationMs)
	}
	return err
}

// truncRunes cuts s to at most n characters (single line).
func truncRunes(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
