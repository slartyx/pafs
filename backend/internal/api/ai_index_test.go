package api_test

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/config"
)

// The ai analysis run by the server: test analyses a sample at once, start switches the nightly
// analysis on (kept, it runs at once here: no hours set) until everything is done, stop off.
func TestAIIndexControl(t *testing.T) {
	e := setup(t)
	fake := fakeEmbedder(t)
	ctx := context.Background()
	cfg := &config.Config{AuthMode: "users", SessionTTL: time.Hour, EmbedURL: fake.URL, EmbedPerSec: 1000, EmbedExcerpt: 30 * time.Second, IOTimeout: time.Minute}
	srv := httptest.NewServer(api.New(cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil).Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	ai := &env{t: t, pool: e.pool, srv: srv, client: &http.Client{Jar: jar}}
	ai.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	type status struct {
		Configured              bool
		Auto                    bool
		Running                 string
		Analysed, Total, Failed int64
		EmbedderError           string
		Last                    *struct {
			Mode           string
			Done, Failed   int64
			Error, Stopped string
		}
	}
	var st status
	wait := func() {
		t.Helper()
		for i := 0; i < 100; i++ {
			ai.json("GET", "/api/admin/ai/index", nil, 200, &st)
			if st.Running == "" {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("analysis did not end: %+v", st)
	}
	ai.json("GET", "/api/admin/ai/index", nil, 200, &st)
	if !st.Configured || st.Auto || st.EmbedderError != "" || st.Analysed != 0 || st.Total == 0 {
		t.Fatalf("status before: %+v", st)
	}

	ai.json("POST", "/api/admin/ai/index", map[string]string{"action": "test"}, 200, nil)
	wait()
	if st.Last == nil || st.Last.Mode != "test" || st.Last.Done == 0 || st.Last.Error != "" {
		t.Fatalf("test run: %+v %+v", st, st.Last)
	}

	// the sample took the few fixture tracks: forget them so the nightly run has work
	e.pool.Exec(ctx, `DELETE FROM emb_clap`)
	e.pool.Exec(ctx, `DELETE FROM emb_failures`)
	ai.json("POST", "/api/admin/ai/index", map[string]string{"action": "start"}, 200, &st)
	wait()
	if !st.Auto || st.Analysed+st.Failed != st.Total || st.Last.Mode != "all" {
		t.Fatalf("after start: %+v %+v", st, st.Last)
	}
	var stored string
	e.pool.QueryRow(ctx, `SELECT value FROM server_settings WHERE key = 'EMBED_AUTO'`).Scan(&stored)
	if stored != "true" {
		t.Fatalf("EMBED_AUTO kept as %q", stored)
	}
	ai.json("POST", "/api/admin/ai/index", map[string]string{"action": "stop"}, 200, &st)
	e.pool.QueryRow(ctx, `SELECT value FROM server_settings WHERE key = 'EMBED_AUTO'`).Scan(&stored)
	if st.Auto || stored != "false" {
		t.Fatalf("after stop: %+v, kept %q", st, stored)
	}
	ai.json("POST", "/api/admin/ai/index", map[string]string{"action": "jump"}, 400, nil)
}
