package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/config"
	"plainaudiofs/internal/embed"
)

// fakeEmbedder stands in for the CLAP service: the vector of an excerpt depends on its size
// (so tracks of one release, which have similar sizes, land near each other), text -> axis 0.
func fakeEmbedder(t *testing.T) *httptest.Server {
	vec := func(axis int, w float32) []float32 {
		v := make([]float32, embed.Dim)
		v[axis%embed.Dim] = 1
		v[(axis+1)%embed.Dim] = w
		return v
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			json.NewEncoder(w).Encode(map[string]any{"model": embed.Model, "dim": embed.Dim, "threads": 1})
		case "/embed/audio":
			b, _ := io.ReadAll(r.Body)
			json.NewEncoder(w).Encode(map[string]any{"embedding": vec(len(b)>>14, 0.5), "windows": 3, "seconds": 30, "decodeMs": 1, "inferMs": 2})
		case "/embed/text":
			var req struct{ Texts []string }
			json.NewDecoder(r.Body).Decode(&req)
			out := [][]float32{}
			for i := range req.Texts {
				out = append(out, vec(i, 0.1))
			}
			json.NewEncoder(w).Encode(map[string]any{"embeddings": out})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestAIBrokenTrack: a track the embedder has no usable vector for (NaN is no JSON) is skipped and
// remembered, the run goes on; an embedder that never gives a usable answer ends the run.
func TestAIBrokenTrack(t *testing.T) {
	e := setup(t)
	good := fakeEmbedder(t).Config.Handler
	var calls, broken atomic.Int32
	broken.Store(1)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/embed/audio" && calls.Add(1) <= broken.Load() {
			w.Write([]byte(`{"embedding": [NaN, NaN]}`))
			return
		}
		good.ServeHTTP(w, r)
	}))
	t.Cleanup(fake.Close)
	ctx := context.Background()
	run := func() (embed.Stats, error) {
		return embed.NewIndexer(e.pool, embed.NewClient(fake.URL), embed.Options{PerSec: 1000, Excerpt: 30 * time.Second}).Run(ctx)
	}

	st, err := run()
	var flacs, nan int64
	e.pool.QueryRow(ctx, `SELECT count(*) FROM tracks WHERE format = 2`).Scan(&flacs)
	e.pool.QueryRow(ctx, `SELECT count(*) FROM emb_failures WHERE message LIKE '%unusable answer%'`).Scan(&nan)
	if err != nil || st.Stopped != "" || st.Done == 0 || st.Failed != flacs+1 || nan != 1 {
		t.Fatalf("one broken track: %+v, err %v, %d marked", st, err, nan)
	}
	if st, err = run(); err != nil || st.Done+st.Failed != 0 {
		t.Fatalf("the broken track is tried again: %+v, err %v", st, err)
	}

	// nothing but unusable answers: the run ends, most tracks stay open
	e.pool.Exec(ctx, `DELETE FROM emb_failures`)
	e.pool.Exec(ctx, `DELETE FROM emb_clap`)
	if _, err := e.pool.Exec(ctx, `INSERT INTO tracks (folder_id, filename, file_sort, title, sort_key, search_text, format, size, mtime, root_idx)
		SELECT folder_id, n || '-copy.mp3', n || '-copy.mp3', title, sort_key, search_text, format, size, mtime, root_idx FROM tracks, generate_series(1, 40) n
		WHERE id = (SELECT min(id) FROM tracks WHERE format = 1)`); err != nil {
		t.Fatal(err)
	}
	var dir, name string
	e.pool.QueryRow(ctx, `SELECT coalesce(lb.roots[t.root_idx + 1], lb.root) || '/' || f.path, t.filename FROM tracks t
		JOIN folders f ON f.id = t.folder_id JOIN libraries lb ON lb.id = f.library_id
		WHERE t.id = (SELECT min(id) FROM tracks WHERE format = 1)`).Scan(&dir, &name)
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 40; n++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d-copy.mp3", n)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	calls.Store(0)
	broken.Store(1 << 30)
	st, err = run()
	e.pool.QueryRow(ctx, `SELECT count(*) FROM emb_failures WHERE message LIKE '%unusable answer%'`).Scan(&nan)
	if err == nil || st.Done != 0 || nan == 0 || nan > 20 {
		t.Fatalf("broken embedder: %+v, err %v, %d marked", st, err, nan)
	}
}

// The total comes from library_stats; the tracks are only counted when those cannot be right.
func TestAICoverageTotal(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var tracks int64
	e.pool.QueryRow(ctx, `SELECT count(*) FROM tracks`).Scan(&tracks)
	check := func(what string, want int64) {
		t.Helper()
		if _, total, _, err := embed.Coverage(ctx, e.pool); err != nil || total != want {
			t.Errorf("%s: total %d, want %d (err %v)", what, total, want, err)
		}
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	check("after a scan", tracks)

	// a wrong number in library_stats shows which of the two was used
	exec(`UPDATE library_stats SET tracks = 1000`)
	var stored int64
	e.pool.QueryRow(ctx, `SELECT sum(tracks) FROM library_stats`).Scan(&stored)
	check("from library_stats", stored)
	exec(`INSERT INTO scan_runs (mode, started_at, updated_at) VALUES ('quick', now() + interval '1 second', now())`)
	check("while a scan runs", stored)
	exec(`UPDATE scan_runs SET updated_at = now() - interval '5 minutes' WHERE status = 'running'`)
	check("scan died", tracks)
	exec(`UPDATE scan_runs SET status = 'aborted' WHERE status = 'running'`)
	check("scan aborted", tracks)
	exec(`UPDATE library_stats SET updated_at = now() + interval '1 minute'`)
	check("totals written since", stored)
	exec(`DELETE FROM library_stats`)
	check("no totals yet", tracks)

	// totals the statistics page counts in the middle of a scan do not pass for the result of that scan
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	exec(`DELETE FROM scan_runs`)
	exec(`INSERT INTO scan_runs (mode, updated_at) VALUES ('quick', now())`)
	e.json("GET", "/api/system", nil, 200, nil)
	exec(`UPDATE library_stats SET tracks = 1000`)
	check("counted during a scan", stored)
	exec(`UPDATE scan_runs SET status = 'aborted' WHERE status = 'running'`)
	check("that scan aborted", tracks)
	exec(`UPDATE libraries SET kind = 'audiobook'`)
	check("no music library", 0)
}

func TestAISearch(t *testing.T) {
	e := setup(t)
	fake := fakeEmbedder(t)
	ctx := context.Background()

	// index everything (local temp files, no brakes needed)
	st, err := embed.NewIndexer(e.pool, embed.NewClient(fake.URL), embed.Options{PerSec: 1000, Excerpt: 30 * time.Second}).Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done, total, failed, _ := embed.Coverage(ctx, e.pool)
	// test.flac files in the fixture are random bytes: skipped as not FLAC, everything else analysed
	var flacs int64
	e.pool.QueryRow(ctx, `SELECT count(*) FROM tracks WHERE format = 2`).Scan(&flacs)
	if st.Done == 0 || done+failed != total || failed != flacs {
		t.Fatalf("indexed %+v; coverage %d/%d, failed %d", st, done, total, failed)
	}
	// a second run has nothing to do; a changed file is done again
	st, _ = embed.NewIndexer(e.pool, embed.NewClient(fake.URL), embed.Options{PerSec: 1000, Excerpt: 30 * time.Second}).Run(ctx)
	if st.Done != 0 {
		t.Fatalf("second run redid %d tracks", st.Done)
	}
	// an mp3 (the flac fixtures are no audio and always fail): track ids come in scan order, not file order
	e.pool.Exec(ctx, `UPDATE tracks SET mtime = mtime + interval '1 second' WHERE id = (SELECT min(id) FROM tracks WHERE format = 1)`)
	st, _ = embed.NewIndexer(e.pool, embed.NewClient(fake.URL), embed.Options{PerSec: 1000, Excerpt: 30 * time.Second}).Run(ctx)
	if st.Done != 1 {
		t.Fatalf("changed file: %d tracks redone, want 1", st.Done)
	}

	// a server with AI search on
	cfg := &config.Config{AuthMode: "users", SessionTTL: time.Hour, EmbedURL: fake.URL}
	srv := httptest.NewServer(api.New(cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil).Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	ai := &env{t: t, pool: e.pool, srv: srv, client: &http.Client{Jar: jar}}
	ai.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	var status struct {
		Enabled  bool  `json:"enabled"`
		Analyzed int64 `json:"analyzed"`
		Total    int64 `json:"total"`
	}
	ai.json("GET", "/api/ai/status", nil, 200, &status)
	if !status.Enabled || status.Analyzed != total-flacs {
		t.Fatalf("status %+v", status)
	}

	type result struct {
		Tracks []struct {
			ID        int64    `json:"id"`
			ReleaseID int64    `json:"releaseId"`
			Score     *float64 `json:"score"`
		} `json:"tracks"`
		Releases []folder `json:"releases"`
		Missing  bool     `json:"missing"`
	}
	var res result
	ai.json("GET", "/api/search/semantic?q=rolling+techno", nil, 200, &res)
	if len(res.Tracks) == 0 || len(res.Releases) == 0 || res.Tracks[0].Score == nil {
		t.Fatalf("semantic: %+v", res)
	}
	for i := 1; i < len(res.Tracks); i++ {
		if *res.Tracks[i].Score > *res.Tracks[i-1].Score+1e-6 {
			t.Fatal("semantic results not ordered by score")
		}
	}
	ai.json("GET", "/api/search/semantic?q=", nil, 400, nil)

	// similar to a track: its own release is left out
	ref := res.Tracks[0]
	ai.json("GET", fmt.Sprintf("/api/tracks/%d/similar", ref.ID), nil, 200, &res)
	for _, tr := range res.Tracks {
		if tr.ReleaseID == ref.ReleaseID {
			t.Fatal("similar tracks contain the reference release")
		}
	}
	for _, r := range res.Releases {
		if r.ID == ref.ReleaseID {
			t.Fatal("similar releases contain the reference release")
		}
	}

	// similar to a whole library root: everything is inside it, so the other library remains
	var libs []struct {
		Name         string `json:"name"`
		RootFolderID int64  `json:"rootFolderId"`
	}
	ai.json("GET", "/api/libraries", nil, 200, &libs)
	ai.json("GET", fmt.Sprintf("/api/folders/%d/similar", libs[0].RootFolderID), nil, 200, &res)
	if res.Missing || len(res.Releases) == 0 {
		t.Fatalf("similar to library %s: %+v", libs[0].Name, res)
	}
	for _, r := range res.Releases {
		if r.Library == libs[0].Name {
			t.Fatalf("result %s lies inside the reference library", r.Name)
		}
	}

	// not analysed -> missing; AI off -> 503
	e.pool.Exec(ctx, `DELETE FROM emb_clap WHERE track_id = $1`, ref.ID)
	ai.json("GET", fmt.Sprintf("/api/tracks/%d/similar", ref.ID), nil, 200, &res)
	if !res.Missing {
		t.Fatal("track without vector not reported as missing")
	}
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	e.json("GET", "/api/search/semantic?q=x", nil, 503, nil)
}
