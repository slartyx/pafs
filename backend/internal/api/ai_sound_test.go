package api_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/config"
	"plainaudiofs/internal/embed"
)

// What the ai atlas says beyond the map: two groups of releases that sound different (techno is
// energetic, ambient calm), one of them with a wrong genre, labels inside the groups, a release
// that is there twice and a single from it, a listener of techno.
func TestAISound(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.pool.Exec(ctx, `DELETE FROM folders`)
	e.pool.Exec(ctx, `DELETE FROM labels`)
	rng := rand.New(rand.NewPCG(1, 1))
	exec := func(sql string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := e.pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	lib := exec(`SELECT min(id)::bigint FROM libraries`)
	label := func(name string) int64 {
		return exec(`INSERT INTO labels (name, name_key, sort_name, search_text) VALUES ($1, lower($1), lower($1), lower($1)) RETURNING id`, name)
	}
	sound := func(axis int) []float32 {
		v := make([]float32, embed.Dim)
		for d := range v {
			v[d] = float32(rng.NormFloat64()) * 0.01
		}
		v[axis] += 1
		return v
	}
	n := 0
	type track struct {
		v  []float32
		ms int
	}
	release := func(name, genre string, labelID int64, tracks ...track) int64 {
		t.Helper()
		n++
		artist := exec(`INSERT INTO artists (name, name_key, sort_name, search_text) VALUES ($1, $1, $1, $1) RETURNING id`, fmt.Sprintf("artist %d", n))
		id := exec(`INSERT INTO folders (library_id, path, name, sort_name, search_text, depth, dir_mtime, seen_scan, has_audio, is_release, genre, label_id, artist_id, rel_year)
			VALUES ($1, $2, $2, $2, $2, 1, now(), 0, true, true, $3, nullif($4::bigint, 0), $5, 2020) RETURNING id`, lib, name, genre, labelID, artist)
		for i, x := range tracks {
			tid := exec(`INSERT INTO tracks (folder_id, filename, file_sort, size, mtime, format, duration_ms, title, sort_key, search_text)
				VALUES ($1, $2, $2, 1000, now(), 1, $3, $2, $2, $2) RETURNING id`, id, fmt.Sprintf("%s-%02d.mp3", name, i+1), x.ms)
			if _, err := e.pool.Exec(ctx, `INSERT INTO emb_clap (track_id, file_size, file_mtime, model, v) VALUES ($1, 1000, now(), $2, $3::vector)`, tid, embed.Model, embed.Literal(x.v)); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	// fakeEmbedder: text i of a request -> axis i; 10 is one of the energetic descriptions, 2 a calm one
	const techno, ambient = 10, 2
	steel, iron, mist := label("Steel"), label("Iron"), label("Mist")
	var tech []int64
	for i := range 30 {
		l := [3]int64{steel, iron, 0}[i%3]
		tech = append(tech, release(fmt.Sprintf("tech-%02d", i), "Techno", l, track{sound(techno), 200000 + 5000*i}))
		if i%3 == 2 {
			l = mist
		} else {
			l = 0
		}
		release(fmt.Sprintf("amb-%02d", i), "Ambient", l, track{sound(ambient), 500000 + 5000*i})
	}
	wrong := release("wrong-tag", "Ambient", 0, track{sound(techno), 900000})
	x, y, z := sound(techno), sound(techno), sound(techno)
	first := release("album-cd", "Techno", 0, track{x, 61000}, track{y, 62000}, track{z, 63000}, track{sound(techno), 20000})
	second := release("album-web", "Techno", 0, track{x, 61500}, track{y, 62500}, track{z, 63500})
	single := release("single", "Techno", 0, track{x, 61200})

	fake := fakeEmbedder(t)
	cfg := &config.Config{AuthMode: "users", SessionTTL: time.Hour, EmbedURL: fake.URL}
	store := auth.NewStore(e.pool, time.Hour)
	if _, err := store.CreateUser(ctx, "guest", "guest-password", false); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(cfg, e.pool, store, e.sc, nil).Handler())
	t.Cleanup(srv.Close)
	login := func(name string) *env {
		jar, _ := cookiejar.New(nil)
		u := &env{t: t, pool: e.pool, srv: srv, client: &http.Client{Jar: jar}}
		u.json("POST", "/api/auth/login", map[string]string{"username": name, "password": name + "-password"}, 200, nil)
		return u
	}
	admin, guest := login("tester"), login("guest")

	type group struct {
		ID               int64
		Name             string
		Releases         int
		Signature, Score float64
	}
	type groupSound struct {
		Releases  int
		Signature float64
		Moods     []int
		Similar   []group
	}
	// before the atlas is computed: no answer, no error
	var g groupSound
	guest.json("GET", fmt.Sprintf("/api/ai/labels/%d", steel), nil, 200, &g)
	if g.Releases != 0 || len(g.Similar) != 0 {
		t.Fatalf("before the atlas: %+v", g)
	}
	guest.json("GET", "/api/ai/insights", nil, 200, nil)

	// labels: Steel sounds like Iron, not like Mist; techno is energetic, ambient calm
	guest.json("GET", fmt.Sprintf("/api/ai/labels/%d", steel), nil, 200, &g)
	if g.Releases != 10 || g.Signature < 0.8 || len(g.Similar) != 2 || g.Similar[0].Name != "Iron" || g.Similar[0].Score <= g.Similar[1].Score || len(g.Moods) != 4 {
		t.Fatalf("label: %+v", g)
	}
	var calm groupSound
	guest.json("GET", fmt.Sprintf("/api/ai/labels/%d", mist), nil, 200, &calm)
	if len(calm.Moods) != 4 || calm.Moods[0] >= g.Moods[0] {
		t.Fatalf("energy: ambient %v, techno %v", calm.Moods, g.Moods)
	}
	guest.json("GET", "/api/ai/labels/999999", nil, 200, &g)
	guest.json("GET", "/api/ai/artists/x", nil, 400, nil)
	var artist int64
	e.pool.QueryRow(ctx, `SELECT artist_id FROM folders WHERE id = $1`, first).Scan(&artist)
	g = groupSound{}
	guest.json("GET", fmt.Sprintf("/api/ai/artists/%d", artist), nil, 200, &g)
	if g.Releases != 1 || g.Signature != 0 {
		t.Fatalf("artist: %+v", g)
	}

	// the map carries the moods, a byte per release
	var m struct {
		IDs   []int64
		Moods map[string]string
	}
	guest.json("GET", "/api/ai/map", nil, 200, &m)
	for _, axis := range []string{"energy", "dark", "vocal", "melodic"} {
		if b, err := base64.StdEncoding.DecodeString(m.Moods[axis]); err != nil || len(b) != len(m.IDs) {
			t.Fatalf("mood %s: %d bytes for %d releases, %v", axis, len(b), len(m.IDs), err)
		}
	}

	// the genre check: the ambient release that sounds like techno, and only that one
	var mis struct {
		Items []struct {
			ID            int64
			Genre, Sounds string
			Votes         int
		}
		Genres []struct{ Name string }
		Total  int
	}
	guest.json("GET", "/api/ai/misfits", nil, 200, &mis)
	if mis.Total != 1 || len(mis.Items) != 1 || mis.Items[0].ID != wrong || mis.Items[0].Genre != "Ambient" || mis.Items[0].Sounds != "Techno" || mis.Items[0].Votes < 13 {
		t.Fatalf("misfits: %+v", mis)
	}
	guest.json("GET", "/api/ai/misfits?genre=Techno", nil, 200, &mis)
	if mis.Total != 0 || len(mis.Genres) != 1 {
		t.Fatalf("misfits of techno: %+v", mis)
	}

	// duplicates: the album twice (its short skit does not count), the single inside both
	var dup struct {
		Running  bool
		Error    string
		Computed *time.Time
		Counts   map[string]int
		Pairs    []struct {
			A, B   struct{ ID int64 }
			Tracks int
		}
		Groups []struct {
			Count  int
			Tracks []struct{ ID, ReleaseID int64 }
		}
		Next *string
	}
	for range 200 {
		guest.json("GET", "/api/ai/duplicates", nil, 200, &dup)
		if !dup.Running && dup.Computed != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if dup.Error != "" || dup.Counts["same"] != 1 || dup.Counts["inside"] != 2 || dup.Counts["tracks"] != 3 {
		t.Fatalf("duplicates: %+v", dup)
	}
	if p := dup.Pairs[0]; p.A.ID != second || p.B.ID != first || p.Tracks != 3 {
		t.Fatalf("the album twice: %+v (cd %d, web %d)", dup.Pairs, first, second)
	}
	dup.Pairs = nil
	guest.json("GET", "/api/ai/duplicates?kind=inside&limit=1", nil, 200, &dup)
	if len(dup.Pairs) != 1 || dup.Pairs[0].A.ID != single || dup.Next == nil {
		t.Fatalf("inside: %+v", dup)
	}
	guest.json("GET", "/api/ai/duplicates?kind=inside&limit=1&cursor="+*dup.Next, nil, 200, &dup)
	if len(dup.Pairs) != 1 || dup.Pairs[0].A.ID != single || dup.Next != nil {
		t.Fatalf("inside, second page: %+v", dup)
	}
	guest.json("GET", "/api/ai/duplicates?kind=tracks", nil, 200, &dup)
	if len(dup.Groups) != 3 || dup.Groups[0].Count != 3 || len(dup.Groups[0].Tracks) != 3 {
		t.Fatalf("recordings: %+v", dup.Groups)
	}
	guest.json("GET", "/api/ai/duplicates?kind=x", nil, 400, nil)

	// listening: the guest plays techno; tips are techno not played yet
	var guestID, testerID int64
	e.pool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'guest'`).Scan(&guestID)
	e.pool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'tester'`).Scan(&testerID)
	type profile struct {
		User                      string
		Plays, Analysed, Releases int
		Enough                    bool
		Moods                     []int
		Genres                    []struct{ Name string }
		Tastes                    []struct {
			Share          int
			Releases, Tips []struct {
				ID    int64
				Genre string
			}
		}
		IDs []int64
	}
	var p profile
	guest.json("GET", "/api/ai/listening", nil, 200, &p)
	if p.Enough || p.Plays != 0 || p.User != "guest" {
		t.Fatalf("nothing played: %+v", p)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO plays (user_id, track_id) SELECT $1, id FROM tracks WHERE folder_id = ANY($2)`, guestID, tech[:8]); err != nil {
		t.Fatal(err)
	}
	guest.json("GET", "/api/ai/listening", nil, 200, &p)
	if !p.Enough || p.Plays != 8 || p.Analysed != 8 || len(p.IDs) != 8 || len(p.Tastes) != 1 || p.Tastes[0].Share != 100 || len(p.Tastes[0].Tips) == 0 || len(p.Tastes[0].Releases) != 3 || p.Moods[0] <= 50 {
		t.Fatalf("listening: %+v", p)
	}
	played := map[int64]bool{}
	for _, id := range tech[:8] {
		played[id] = true
	}
	for _, x := range p.Tastes[0].Tips {
		if played[x.ID] || (x.Genre != "Techno" && x.ID != wrong) {
			t.Fatalf("tip %+v", x)
		}
	}
	// others: admins only, without the releases played
	guest.json("GET", fmt.Sprintf("/api/ai/listening?user=%d", testerID), nil, 403, nil)
	guest.json("GET", "/api/ai/listeners", nil, 403, nil)
	p = profile{}
	admin.json("GET", fmt.Sprintf("/api/ai/listening?user=%d", guestID), nil, 200, &p)
	if p.User != "guest" || !p.Enough || len(p.Moods) != 4 || len(p.IDs) != 0 || len(p.Tastes[0].Releases) != 0 || len(p.Tastes[0].Tips) == 0 {
		t.Fatalf("a listener seen by the admin: %+v", p)
	}
	admin.json("GET", "/api/ai/listening?user=999999", nil, 404, nil)
	var who []struct {
		ID, Plays int64
		Name      string
	}
	admin.json("GET", "/api/ai/listeners", nil, 200, &who)
	if len(who) != 1 || who[0].ID != guestID || who[0].Plays != 8 {
		t.Fatalf("listeners: %+v", who)
	}
}
