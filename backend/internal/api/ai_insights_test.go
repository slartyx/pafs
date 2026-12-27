package api_test

import (
	"context"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/config"
	"plainaudiofs/internal/embed"
)

// The ai atlas: every analysed release on the map (0..1), in a cluster with CLAP's names, the
// numbers right; kept for an hour.
func TestAIInsights(t *testing.T) {
	e := setup(t)
	fake := fakeEmbedder(t)
	ctx := context.Background()
	if _, err := embed.NewIndexer(e.pool, embed.NewClient(fake.URL), embed.Options{PerSec: 1000, Excerpt: 30 * time.Second}).Run(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{AuthMode: "users", SessionTTL: time.Hour, EmbedURL: fake.URL}
	srv := httptest.NewServer(api.New(cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil).Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	ai := &env{t: t, pool: e.pool, srv: srv, client: &http.Client{Jar: jar}}
	ai.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	var a struct {
		Tracks, Total, Releases int64
		Sample, Mapped          int
		Labeled                 bool
		Computed                time.Time
		Clusters                []struct {
			Size     int
			Tags     []string
			Releases []struct{ ID int64 }
		}
	}
	ai.json("GET", "/api/ai/insights", nil, 200, &a)
	var releases int64
	e.pool.QueryRow(ctx, `SELECT count(DISTINCT coalesce(p.id, f.id)) FROM emb_clap e JOIN tracks t ON t.id = e.track_id
		JOIN folders f ON f.id = t.folder_id LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id`).Scan(&releases)
	if a.Tracks == 0 || a.Releases != releases || a.Sample != int(releases) || a.Mapped != a.Sample || !a.Labeled {
		t.Fatalf("atlas: %d tracks, %d releases (want %d), sample %d, mapped %d, labeled %v", a.Tracks, a.Releases, releases, a.Sample, a.Mapped, a.Labeled)
	}
	inClusters := 0
	for _, c := range a.Clusters {
		inClusters += c.Size
		if len(c.Tags) == 0 || len(c.Releases) == 0 {
			t.Fatalf("cluster without names or releases: %+v", c)
		}
	}
	if inClusters != a.Mapped {
		t.Fatalf("clusters hold %d of %d releases", inClusters, a.Mapped)
	}
	// the map: every release, in columns, with its values in the lists
	var m struct {
		IDs                          []int64
		X, Y, C                      []int
		Genre, Label, Lib, Month     []int
		Year                         []int
		Genres, Labels, Libs, Months []string
	}
	ai.json("GET", "/api/ai/map", nil, 200, &m)
	if len(m.IDs) != a.Mapped || len(m.X) != len(m.IDs) || len(m.Y) != len(m.IDs) || len(m.C) != len(m.IDs) || len(m.Month) != len(m.IDs) || len(m.Lib) != len(m.IDs) {
		t.Fatalf("map: %d ids, %d x, %d y, %d c (mapped %d)", len(m.IDs), len(m.X), len(m.Y), len(m.C), a.Mapped)
	}
	type pt struct {
		ID   int64
		X, Y float32
		C    int
	}
	points := make([]pt, len(m.IDs))
	for i, id := range m.IDs {
		if m.X[i] < 0 || m.X[i] > 65535 || m.C[i] >= len(a.Clusters) || m.Lib[i] <= 0 || m.Lib[i] >= len(m.Libs) || m.Month[i] <= 0 || m.Month[i] >= len(m.Months) ||
			m.Genre[i] >= len(m.Genres) || m.Label[i] >= len(m.Labels) {
			t.Fatalf("map point %d: %+v", i, m)
		}
		points[i] = pt{id, float32(m.X[i]) / 65535, float32(m.Y[i]) / 65535, m.C[i]}
	}
	// placed: a release lands where the map has it; one without sound vectors is left out
	var placed []struct {
		ID               int64
		X, Y             float32
		C                int
		Name, Lib, Month string
	}
	ids := []int64{points[0].ID, points[len(points)-1].ID, 99999999}
	ai.json("POST", "/api/ai/place", map[string]any{"ids": ids}, 200, &placed)
	if len(placed) != 2 {
		t.Fatalf("placed: %+v", placed)
	}
	for _, q := range placed {
		for _, p := range points {
			if p.ID == q.ID && (math.Abs(float64(p.X-q.X)) > 1e-3 || math.Abs(float64(p.Y-q.Y)) > 1e-3 || q.C < 0 || q.C >= len(a.Clusters)) {
				t.Fatalf("placed %+v, on the map %+v", q, p)
			}
		}
	}
	ai.json("POST", "/api/ai/place", map[string]any{"ids": make([]int64, 501)}, 400, nil)
	for _, q := range placed {
		if q.Name == "" || q.Lib == "" || q.Month == "" {
			t.Fatalf("placed without name, library or month: %+v", q)
		}
	}

	// a journey: from the first release to the last, every stop another release, both ends on it
	var j struct {
		Tracks []struct{ ID int64 }
		Stops  []struct {
			ID, Track int64
			Placed    bool
		}
	}
	from, to := points[0].ID, points[len(points)-1].ID
	ai.json("POST", "/api/ai/journey", map[string]any{"from": from, "to": to, "steps": 5}, 200, &j)
	if len(j.Stops) < 2 || len(j.Stops) > 5 || len(j.Tracks) != len(j.Stops) || j.Stops[0].ID != from || j.Stops[len(j.Stops)-1].ID != to {
		t.Fatalf("journey: %+v", j)
	}
	seen := map[int64]bool{}
	for i, st := range j.Stops {
		if seen[st.ID] || !st.Placed || st.Track != j.Tracks[i].ID {
			t.Fatalf("journey stop %d: %+v (tracks %+v)", i, st, j.Tracks)
		}
		seen[st.ID] = true
	}
	ai.json("POST", "/api/ai/journey", map[string]any{"from": from, "to": from}, 400, nil)
	ai.json("POST", "/api/ai/journey", map[string]any{"from": from, "to": 99999999}, 409, nil)

	// names for what the map shows, a name search lights releases up
	var names []struct {
		ID   int64
		Name string
	}
	ai.json("POST", "/api/ai/names", map[string]any{"ids": []int64{from, to}}, 200, &names)
	if len(names) != 2 || names[0].Name == "" {
		t.Fatalf("names: %+v", names)
	}
	var found struct{ IDs []int64 }
	ai.json("GET", "/api/ai/find?q="+url.QueryEscape(names[0].Name), nil, 200, &found)
	if !slices.Contains(found.IDs, names[0].ID) {
		t.Fatalf("find %q: %v", names[0].Name, found.IDs)
	}
	ai.json("GET", "/api/ai/find", nil, 400, nil)

	// kept: the second answer is the same computation
	first := a.Computed
	ai.json("GET", "/api/ai/insights", nil, 200, &a)
	if !a.Computed.Equal(first) {
		t.Fatalf("computed again: %v, %v", first, a.Computed)
	}
}
