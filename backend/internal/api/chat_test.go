package api_test

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"
)

type chatMsg struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Body     string `json:"body"`
}

// sseEvents reads "event: x / data: y" pairs from a live stream into a channel.
func sseEvents(t *testing.T, resp *http.Response) <-chan [2]string {
	ch := make(chan [2]string, 32)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(resp.Body)
		var name string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				name = line[7:]
			case strings.HasPrefix(line, "data: "):
				ch <- [2]string{name, line[6:]}
			}
		}
	}()
	return ch
}

func waitEvent(t *testing.T, ch <-chan [2]string, name, contains string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed while waiting for %s %q", name, contains)
			}
			if ev[0] == name && strings.Contains(ev[1], contains) {
				return
			}
		case <-deadline:
			t.Fatalf("no %s event containing %q", name, contains)
		}
	}
}

func TestChat(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	e.json("POST", "/api/admin/users", map[string]any{"username": "anna", "password": "anna-password", "isAdmin": false}, 201, nil)

	// anna: a second browser
	jar, _ := cookiejar.New(nil)
	anna := &env{t: t, pool: e.pool, sc: e.sc, srv: e.srv, client: &http.Client{Jar: jar}, root: e.root}
	anna.json("POST", "/api/auth/login", map[string]string{"username": "anna", "password": "anna-password"}, 200, nil)

	// tester opens the live stream and sees itself, then anna coming online
	resp := e.do("GET", "/api/chat/events", nil, nil)
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") || resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("events: %d %v", resp.StatusCode, resp.Header)
	}
	events := sseEvents(t, resp)
	waitEvent(t, events, "presence", `"tester"`)
	annaResp := anna.do("GET", "/api/chat/events", nil, nil)
	defer annaResp.Body.Close() // also on a failed check: an open stream blocks the server's Close
	waitEvent(t, events, "presence", `"anna"`)
	var online []struct{ Username string }
	e.json("GET", "/api/chat/online", nil, 200, &online)
	if len(online) != 2 || online[0].Username != "anna" {
		t.Fatalf("online: %+v", online)
	}

	// anna writes: tester gets it live; empty and oversized messages are refused
	var m chatMsg
	anna.json("POST", "/api/chat/messages", map[string]string{"body": "  hallo\r\n\n\n\nwelt\x07 "}, 201, &m)
	if m.Body != "hallo\n\nwelt" || m.Username != "anna" {
		t.Fatalf("message: %+v", m)
	}
	waitEvent(t, events, "message", `"hallo\n\nwelt"`)
	anna.json("POST", "/api/chat/messages", map[string]string{"body": " \n "}, 400, nil)
	anna.json("POST", "/api/chat/messages", map[string]string{"body": strings.Repeat("x", 1001)}, 400, nil)

	// history, oldest first, paged with before=
	for i := range 3 {
		e.json("POST", "/api/chat/messages", map[string]string{"body": fmt.Sprintf("nr %d", i)}, 201, nil)
	}
	var hist []chatMsg
	e.json("GET", "/api/chat/messages?limit=2", nil, 200, &hist)
	if len(hist) != 2 || hist[0].Body != "nr 1" || hist[1].Body != "nr 2" {
		t.Fatalf("history: %+v", hist)
	}
	e.json("GET", fmt.Sprintf("/api/chat/messages?before=%d", hist[0].ID), nil, 200, &hist)
	if len(hist) != 2 || hist[0].Body != "hallo\n\nwelt" {
		t.Fatalf("older: %+v", hist)
	}

	// flood limit: 5 messages per 10 s (tester already sent 3)
	e.json("POST", "/api/chat/messages", map[string]string{"body": "4"}, 201, nil)
	e.json("POST", "/api/chat/messages", map[string]string{"body": "5"}, 201, nil)
	e.json("POST", "/api/chat/messages", map[string]string{"body": "6"}, 429, nil)

	// deleting: only your own message, an admin any; emptying the whole chat is admin-only
	var mine chatMsg
	anna.json("POST", "/api/chat/messages", map[string]string{"body": "weg damit"}, 201, &mine)
	anna.json("DELETE", fmt.Sprintf("/api/chat/messages/%d", hist[1].ID), nil, 404, nil)
	anna.json("DELETE", fmt.Sprintf("/api/chat/messages/%d", mine.ID), nil, 200, nil)
	waitEvent(t, events, "delete", fmt.Sprintf(`"id":%d`, mine.ID))
	e.json("DELETE", fmt.Sprintf("/api/chat/messages/%d", m.ID), nil, 200, nil)
	anna.json("DELETE", "/api/chat/messages", nil, 403, nil)
	e.json("DELETE", "/api/chat/messages", nil, 200, nil)
	waitEvent(t, events, "clear", `"ok":true`)
	hist = nil
	e.json("GET", "/api/chat/messages", nil, 200, &hist)
	if len(hist) != 0 {
		t.Fatalf("expected empty chat after clear, got %+v", hist)
	}

	// now playing: anna reports a track id, everybody sees its title from the database
	var tr page[track]
	e.json("GET", "/api/search/tracks?q=first", nil, 200, &tr)
	if len(tr.Items) == 0 {
		t.Fatal("no track to play")
	}
	anna.json("POST", "/api/chat/nowplaying", map[string]any{"trackId": tr.Items[0].ID, "playing": true, "positionMs": 61000}, 200, nil)
	waitEvent(t, events, "presence", `"nowPlaying":{"trackId":`+fmt.Sprint(tr.Items[0].ID))
	var np []struct {
		Username   string
		NowPlaying *struct {
			Title      string `json:"title"`
			Release    string `json:"release"`
			Playing    bool   `json:"playing"`
			PositionMs int64  `json:"positionMs"`
		} `json:"nowPlaying"`
	}
	e.json("GET", "/api/chat/online", nil, 200, &np)
	if np[0].NowPlaying == nil || np[0].NowPlaying.Title != tr.Items[0].Title || np[0].NowPlaying.Release == "" || np[0].NowPlaying.PositionMs < 61000 {
		t.Fatalf("now playing: %+v", np[0].NowPlaying)
	}
	anna.json("POST", "/api/chat/nowplaying", map[string]any{"trackId": 99999999, "playing": true, "positionMs": 0}, 404, nil)
	anna.json("POST", "/api/chat/nowplaying", map[string]any{"trackId": nil, "playing": false, "positionMs": 0}, 200, nil)
	np = nil // decode fresh: a missing field would keep the old pointer
	e.json("GET", "/api/chat/online", nil, 200, &np)
	if np[0].NowPlaying != nil {
		t.Fatal("now playing not cleared")
	}

	// two tabs: the phone plays, the desktop tab reports its paused track later (e.g. after it
	// reconnected): the playing one stays visible; when the phone's stream ends, the desktop's shows
	var tr2 page[track]
	e.json("GET", "/api/search/tracks?q=second", nil, 200, &tr2)
	if len(tr2.Items) == 0 {
		t.Fatal("no second track")
	}
	phone := anna.do("GET", "/api/chat/events?tab=phone", nil, nil)
	defer phone.Body.Close()
	anna.json("POST", "/api/chat/nowplaying?tab=phone", map[string]any{"trackId": tr.Items[0].ID, "playing": true, "positionMs": 0}, 200, nil)
	anna.json("POST", "/api/chat/nowplaying?tab=desk", map[string]any{"trackId": tr2.Items[0].ID, "playing": false, "positionMs": 5000}, 200, nil)
	waitEvent(t, events, "presence", `"positionMs"`)
	np = nil
	e.json("GET", "/api/chat/online", nil, 200, &np)
	if np[0].NowPlaying == nil || np[0].NowPlaying.Title != tr.Items[0].Title || !np[0].NowPlaying.Playing {
		t.Fatalf("two tabs: %+v, want the playing phone track", np[0].NowPlaying)
	}
	phone.Body.Close()
	waitEvent(t, events, "presence", `"title":`+fmt.Sprintf("%q", tr2.Items[0].Title))

	// anna logs out: her stream ends; after the grace period she is offline (not waited for here)
	annaResp.Body.Close()
	anna.json("POST", "/api/auth/logout", map[string]string{}, 200, nil)
	anna.json("GET", "/api/chat/messages", nil, 401, nil)
}

// The chat keeps its newest 1,000 messages: a new message removes what is older.
func TestChatKeepsNewest(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	if _, err := e.pool.Exec(ctx, `INSERT INTO chat_messages (username, body) SELECT 'old', 'm' || g FROM generate_series(1, 1005) g`); err != nil {
		t.Fatal(err)
	}
	e.json("POST", "/api/chat/messages", map[string]string{"body": "hello"}, 201, nil)
	var n int
	var newest string
	e.pool.QueryRow(ctx, `SELECT count(*), (SELECT body FROM chat_messages ORDER BY id DESC LIMIT 1) FROM chat_messages`).Scan(&n, &newest)
	if n != 1000 || newest != "hello" {
		t.Fatalf("%d messages kept (newest %q), want 1000", n, newest)
	}
}
