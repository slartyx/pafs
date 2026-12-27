package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/cast"
	"plainaudiofs/internal/config"
)

func TestCastAPI(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	var off struct {
		Enabled bool `json:"enabled"`
	}
	e.json("GET", "/api/cast/devices", nil, 200, &off)
	if off.Enabled {
		t.Fatal("casting on without StartCast")
	}
	e.json("PUT", "/api/cast/x/queue", map[string]any{}, 404, nil)

	// a server with casting on and one fixed device nobody answers at
	cfg := *e.cfg
	cfg.Cast, cfg.ListenAddr = true, ":8080"
	cfg.CastDevices = []config.CastDevice{{Name: "tv", Addr: "127.0.0.1:1"}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srv := api.New(&cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil)
	srv.StartCast(ctx)
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	c := &env{t: t, pool: e.pool, srv: hs, client: &http.Client{Jar: jar}}
	c.json("GET", "/api/cast/devices", nil, 401, nil)
	c.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	var on struct {
		Enabled bool `json:"enabled"`
		Devices []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Static bool   `json:"static"`
		} `json:"devices"`
		Sessions []any `json:"sessions"`
	}
	c.json("GET", "/api/cast/devices", nil, 200, &on)
	if !on.Enabled || len(on.Devices) != 1 || on.Devices[0].Name != "tv" || !on.Devices[0].Static || len(on.Sessions) != 0 {
		t.Fatalf("devices: %+v", on)
	}
	dev := on.Devices[0].ID
	var trackID int64
	if err := e.pool.QueryRow(ctx, `SELECT min(id) FROM tracks WHERE format = 1`).Scan(&trackID); err != nil {
		t.Fatal(err)
	}
	c.json("PUT", "/api/cast/"+dev+"/queue", map[string]any{"items": []any{}, "current": "a"}, 400, nil)
	c.json("PUT", "/api/cast/"+dev+"/queue", map[string]any{"items": []any{map[string]any{"uid": "a b", "trackId": trackID}}, "current": "a b"}, 400, nil)
	q := map[string]any{"items": []any{map[string]any{"uid": "a", "trackId": trackID}}, "current": "a", "playing": true}
	c.json("PUT", "/api/cast/nope/queue", q, 404, nil)
	c.json("PUT", "/api/cast/"+dev+"/queue", q, 502, nil) // nothing listens on port 1
	c.json("POST", "/api/cast/"+dev+"/pause", map[string]any{}, 404, nil)
	c.json("POST", "/api/cast/"+dev+"/jump", map[string]any{}, 400, nil)
	c.json("POST", "/api/cast/"+dev+"/jump", map[string]any{"uid": "a", "client": "tab", "seq": 3}, 404, nil)
	c.json("POST", "/api/cast/"+dev+"/stop", map[string]any{}, 404, nil)
	c.json("DELETE", "/api/cast/"+dev, nil, 404, nil)
	c.json("POST", "/api/cast/devices/refresh", map[string]any{}, 202, nil)

	// links for casting from the browser: signed stream and cover paths
	var links []struct {
		TrackID     int64  `json:"trackId"`
		URL         string `json:"url"`
		Cover       string `json:"cover"`
		ContentType string `json:"contentType"`
		Title       string `json:"title"`
		Playable    bool   `json:"playable"`
	}
	c.json("POST", "/api/cast/links", map[string]any{"tracks": []int64{trackID, -1}}, 200, &links)
	if len(links) != 1 || links[0].TrackID != trackID || !strings.HasPrefix(links[0].URL, fmt.Sprintf("/api/stream/%d?st=", trackID)) ||
		links[0].ContentType != "audio/mpeg" || links[0].Title == "" || !links[0].Playable ||
		(links[0].Cover != "" && !strings.Contains(links[0].Cover, "/cover?st=")) {
		t.Fatalf("links: %+v", links)
	}
	c.json("POST", "/api/cast/links", map[string]any{"tracks": []int64{}}, 400, nil)
}

// The devices of the server's network are only for clients in it; the rest cast from the browser.
func TestCastOnlyFromTheLAN(t *testing.T) {
	e := setup(t)
	cfg := *e.cfg
	cfg.Cast, cfg.ListenAddr = true, ":8080"
	cfg.CastDevices = []config.CastDevice{{Name: "tv", Addr: "127.0.0.1:1"}}
	cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")} // the test client acts as the proxy
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srv := api.New(&cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil)
	srv.StartCast(ctx)
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	c := &env{t: t, pool: e.pool, srv: hs, client: &http.Client{Jar: jar}}
	c.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	type devices struct {
		Enabled bool             `json:"enabled"`
		Local   bool             `json:"local"`
		Devices []map[string]any `json:"devices"`
	}
	get := func(from string) (devices, int) {
		t.Helper()
		resp := c.do("GET", "/api/cast/devices", nil, map[string]string{"X-Forwarded-For": from})
		defer resp.Body.Close()
		var d devices
		json.NewDecoder(resp.Body).Decode(&d)
		return d, resp.StatusCode
	}
	if d, st := get("192.168.1.20"); st != 200 || !d.Local || len(d.Devices) != 1 {
		t.Fatalf("from the LAN: %d %+v", st, d)
	}
	d, st := get("203.0.113.7")
	if st != 200 || !d.Enabled || d.Local || len(d.Devices) != 0 {
		t.Fatalf("from outside: %d %+v", st, d)
	}
	outside := map[string]string{"X-Forwarded-For": "203.0.113.7", "X-Pafs": "1"}
	for _, req := range [][2]string{{"PUT", "/api/cast/x/queue"}, {"POST", "/api/cast/x/pause"}, {"DELETE", "/api/cast/x"}, {"POST", "/api/cast/devices/refresh"}} {
		resp := c.do(req[0], req[1], map[string]any{}, outside)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s from outside: %d", req[0], req[1], resp.StatusCode)
		}
	}
	// the browser's own devices: links are for everybody
	var trackID int64
	if err := e.pool.QueryRow(ctx, `SELECT min(id) FROM tracks`).Scan(&trackID); err != nil {
		t.Fatal(err)
	}
	resp := c.do("POST", "/api/cast/links", map[string]any{"tracks": []int64{trackID}}, outside)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("links from outside: %d", resp.StatusCode)
	}
}

// A session that was running when pafs stopped is listed again right after the start.
func TestCastSessionsOverARestart(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var trackID, userID int64
	if err := e.pool.QueryRow(ctx, `SELECT (SELECT min(id) FROM tracks), (SELECT id FROM users WHERE username = 'tester')`).Scan(&trackID, &userID); err != nil {
		t.Fatal(err)
	}
	state := fmt.Sprintf(`{"name": "tv", "kind": "cast", "addr": "127.0.0.1:1", "userId": %d, "user": "tester", "repeat": "off", "cur": "a",
		"handed": [{"key": "a.7", "uid": "a"}], "at": 0, "n": 7, "state": "playing", "volume": 0.4}`, userID)
	for dev, st := range map[string]string{"dev-1": state, "dev-broken": `{"cur": "zzz"}`} {
		if _, err := e.pool.Exec(ctx, `INSERT INTO cast_sessions (device_id, sid, user_id, queue, state) VALUES ($1, 's', $2, $3, $4)`,
			dev, userID, fmt.Sprintf(`[{"uid": "a", "trackId": %d}]`, trackID), st); err != nil {
			t.Fatal(err)
		}
	}
	cfg := *e.cfg
	cfg.Cast, cfg.ListenAddr = true, ":8080"
	srv := api.New(&cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil)
	srv.StartCast(ctx)
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	c := &env{t: t, pool: e.pool, srv: hs, client: &http.Client{Jar: jar}}
	c.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	var on struct {
		Devices  []struct{ ID, Name string }
		Sessions []struct {
			DeviceID   string
			UID        string
			TrackID    int64
			State      string
			Connecting bool
		}
	}
	c.json("GET", "/api/cast/devices", nil, 200, &on)
	if len(on.Sessions) != 1 || on.Sessions[0].DeviceID != "dev-1" || on.Sessions[0].UID != "a" || on.Sessions[0].TrackID != trackID || !on.Sessions[0].Connecting {
		t.Fatalf("sessions: %+v", on)
	}
	left := func(want int) {
		t.Helper()
		var n int
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if e.pool.QueryRow(ctx, `SELECT count(*) FROM cast_sessions`).Scan(&n); n == want {
				return
			}
		}
		t.Fatalf("%d saved sessions, want %d", n, want)
	}
	left(1) // the unusable one is gone
	c.json("DELETE", "/api/cast/dev-1", nil, 200, nil)
	left(0)

	// the stored form: the queue is written only when it changed, another session's row stays
	lib := srv.CastLibrary()
	save := func(sid, queue, state string) {
		t.Helper()
		v := cast.SavedSession{DeviceID: "dev-2", SID: sid, UserID: userID, State: []byte(state)}
		if queue != "" {
			v.Queue = []byte(queue)
		}
		if err := lib.SaveSession(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	save("one", `[{"uid": "a", "trackId": 1}]`, `{"at": 1}`)
	save("one", "", `{"at": 2}`)
	if err := lib.SaveSession(ctx, cast.SavedSession{DeviceID: "dev-2", SID: "other", UserID: userID, State: []byte(`{"at": 3}`)}); !errors.Is(err, cast.ErrNotSaved) {
		t.Fatalf("not its row: %v", err)
	}
	list, err := lib.SavedSessions(ctx)
	if err != nil || len(list) != 1 || list[0].SID != "one" || !strings.Contains(string(list[0].Queue), `"a"`) || string(list[0].State) != `{"at": 2}` {
		t.Fatalf("stored: %+v, %v", list, err)
	}
	if err := lib.DropSession(ctx, "dev-2", "other"); err != nil {
		t.Fatal(err)
	}
	left(1)
	save("other", `[]`, `{}`) // a new session on the same device takes the row
	lib.DropSession(ctx, "dev-2", "one")
	left(1)
	lib.DropSession(ctx, "dev-2", "other")
	left(0)
}
