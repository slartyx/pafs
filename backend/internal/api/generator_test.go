package api_test

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"path/filepath"
	"strconv"
	"testing"

	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/db"
	"plainaudiofs/internal/scanner"
)

type genTrack struct {
	ID        int64  `json:"id"`
	ReleaseID int64  `json:"releaseId"`
	Release   string `json:"release"`
	Filename  string `json:"filename"`
}

type genDraw struct {
	Tracks          []genTrack `json:"tracks"`
	MatchedTracks   int64      `json:"matchedTracks"`
	MatchedReleases int64      `json:"matchedReleases"`
	Releases        []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"releases"`
}

// genSetup adds a German release with two discs, a Finnish one and a track with a unique title
// to the test library, and logs in.
func genSetup(t *testing.T) *env {
	e := setup(t)
	labels := filepath.Join(e.root, "labels", "Label_A_(LA)", "Kraftwerk-Mensch_Maschine-(LA010)-DE-1978-GRP")
	write(t, filepath.Join(labels, "CD1", "101-kraftwerk-die_roboter.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(labels, "CD1", "102-kraftwerk-spacelab.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(labels, "CD2", "201-kraftwerk-das_model.mp3"), randomBytes(8<<10))
	month := filepath.Join(e.root, "mp3", "2024", "2024-10")
	write(t, filepath.Join(month, "Eppu_Normaali-Kaljaa-FI-2002-GRP", "01-eppu_normaali-one.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(month, "Eppu_Normaali-Kaljaa-FI-2002-GRP", "02-eppu_normaali-two.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(month, "Other-Album-WEB-2024-XYZ", "02-other-zebrafish.flac"), randomBytes(8<<10))
	if err := e.sc.Run(context.Background(), scanner.Quick); err != nil {
		t.Fatal(err)
	}
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	return e
}

func TestGenerator(t *testing.T) {
	e := genSetup(t)
	ctx := context.Background()
	run := func(rules map[string]any) genDraw {
		t.Helper()
		var d genDraw
		e.json("POST", "/api/generator/run", rules, 200, &d)
		return d
	}
	var totalTracks, totalReleases int64
	e.pool.QueryRow(ctx, `SELECT count(*) FROM folders WHERE is_release`).Scan(&totalReleases)
	e.pool.QueryRow(ctx, `SELECT sum(rel_tracks) FROM folders WHERE is_release`).Scan(&totalTracks)

	// the options list only what is there; releases without a tag come last as "none"
	var opts struct {
		Langs []struct {
			Name  string `json:"name"`
			Count int    `json:"count"`
		} `json:"langs"`
		YearMin int `json:"yearMin"`
	}
	e.json("GET", "/api/generator/options", nil, 200, &opts)
	if len(opts.Langs) != 3 || opts.Langs[2].Name != "none" || opts.Langs[2].Count != int(totalReleases)-2 || opts.YearMin != 1978 {
		t.Fatalf("options: %+v", opts)
	}

	// mode releases: release dirs, no tracks; their tracks in album order come separately
	d := run(map[string]any{"langs": []string{"de"}, "mode": "releases", "max": 1})
	if len(d.Releases) != 1 || len(d.Tracks) != 0 || d.MatchedReleases != 1 || d.MatchedTracks != 3 ||
		d.Releases[0].Name != "Kraftwerk-Mensch_Maschine-(LA010)-DE-1978-GRP" {
		t.Fatalf("de releases: %+v", d)
	}
	var tracks []genTrack
	e.json("POST", "/api/generator/tracks", map[string]any{"releaseIds": []int64{d.Releases[0].ID}}, 200, &tracks)
	if len(tracks) != 3 || tracks[0].Filename != "101-kraftwerk-die_roboter.mp3" || tracks[2].Filename != "201-kraftwerk-das_model.mp3" {
		t.Fatalf("tracks of the drawn release: %+v", tracks)
	}
	// max counts releases
	if d = run(map[string]any{"mode": "releases", "max": 3}); len(d.Releases) != 3 || d.MatchedReleases != totalReleases {
		t.Fatalf("max 3 releases: %d of %d", len(d.Releases), d.MatchedReleases)
	}
	// mode tracks: distinct random tracks, max of them
	d = run(map[string]any{"langs": []string{"none"}, "max": 2})
	if len(d.Tracks) != 2 || d.Tracks[0].ID == d.Tracks[1].ID || d.MatchedReleases != totalReleases-2 {
		t.Fatalf("no tag: %+v", d)
	}
	for _, tr := range d.Tracks {
		if tr.Release == "Kraftwerk-Mensch_Maschine-(LA010)-DE-1978-GRP" || tr.Release == "Eppu_Normaali-Kaljaa-FI-2002-GRP" {
			t.Fatalf("tagged release with lang none: %+v", tr)
		}
	}
	d = run(map[string]any{"max": 2000})
	seen := map[int64]bool{}
	for _, tr := range d.Tracks {
		seen[tr.ID] = true
	}
	if d.MatchedTracks != totalTracks || len(d.Tracks) != int(totalTracks) || len(seen) != int(totalTracks) {
		t.Fatalf("all: %d tracks (%d distinct) of %d matched, want %d", len(d.Tracks), len(seen), d.MatchedTracks, totalTracks)
	}
	if d = run(map[string]any{"yearFrom": 1970, "yearTo": 1990}); d.MatchedReleases != 1 || len(d.Tracks) != 3 {
		t.Fatalf("years: %+v", d)
	}
	if d = run(map[string]any{"langs": []string{"de", "fi"}, "mode": "releases", "max": 100}); len(d.Releases) != 2 || d.MatchedTracks != 5 {
		t.Fatalf("de+fi: %+v", d)
	}
	if d = run(map[string]any{"genres": []string{"Techno"}}); d.MatchedReleases != 1 || len(d.Tracks) != 1 {
		t.Fatalf("genre: %+v", d)
	}

	// text: a release name brings all its tracks, a track title only that track (mode tracks) or
	// its release (mode releases)
	if d = run(map[string]any{"q": "kaljaa"}); len(d.Tracks) != 2 {
		t.Fatalf("q release name: %+v", d)
	}
	if d = run(map[string]any{"q": "zebrafish"}); len(d.Tracks) != 1 || d.Tracks[0].Filename != "02-other-zebrafish.flac" {
		t.Fatalf("q track title: %+v", d)
	}
	if d = run(map[string]any{"q": "zebrafish", "mode": "releases"}); len(d.Releases) != 1 || d.Releases[0].Name != "Other-Album-WEB-2024-XYZ" {
		t.Fatalf("q track title, releases: %+v", d)
	}
	if d = run(map[string]any{"q": "zebrafish", "langs": []string{"fi"}}); len(d.Tracks) != 0 || d.MatchedTracks != 0 {
		t.Fatalf("q and a filter: %+v", d)
	}

	// added within: a release added long ago drops out
	if _, err := e.pool.Exec(ctx, `UPDATE folders SET added_at = now() - interval '400 days' WHERE name LIKE 'Kraftwerk%'`); err != nil {
		t.Fatal(err)
	}
	if d = run(map[string]any{"addedDays": 365, "max": 2000}); d.MatchedTracks != totalTracks-3 {
		t.Fatalf("added within: %d of %d", d.MatchedTracks, totalTracks)
	}

	// artist and label by id, or by name when the id changed
	var artistID, labelID int64
	e.pool.QueryRow(ctx, `SELECT artist_id FROM folders WHERE name LIKE 'Eppu%'`).Scan(&artistID)
	e.pool.QueryRow(ctx, `SELECT label_id FROM folders WHERE name LIKE 'Kraftwerk%'`).Scan(&labelID)
	if d = run(map[string]any{"artist": map[string]any{"id": artistID, "name": "Eppu Normaali"}}); d.MatchedReleases != 1 {
		t.Fatalf("artist: %+v", d)
	}
	if d = run(map[string]any{"artist": map[string]any{"id": -1, "name": "Eppu Normaali"}}); d.MatchedReleases != 1 {
		t.Fatalf("artist by name: %+v", d)
	}
	if d = run(map[string]any{"label": map[string]any{"id": labelID, "name": "x"}, "langs": []string{"de"}}); d.MatchedReleases != 1 {
		t.Fatalf("label: %+v", d)
	}

	// the artist link of the player: by the track's artist name, else the release's artist
	var found struct {
		ID int64 `json:"id"`
	}
	e.json("GET", "/api/artists/find?name=eppu%20normaali", nil, 200, &found)
	if found.ID != artistID {
		t.Fatalf("find artist by name: %d, want %d", found.ID, artistID)
	}
	var eppu int64
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name LIKE 'Eppu%'`).Scan(&eppu)
	found.ID = 0
	e.json("GET", "/api/artists/find?name=Someone%20Else&release="+strconv.FormatInt(eppu, 10), nil, 200, &found)
	if found.ID != artistID {
		t.Fatalf("find artist by release: %d, want %d", found.ID, artistID)
	}
	e.json("GET", "/api/artists/find?name=Someone%20Else", nil, 404, nil)

	for _, bad := range []map[string]any{{"max": 2001}, {"mode": "albums"}, {"langs": []string{"deu"}}, {"yearFrom": 20}, {"addedDays": -1}} {
		e.json("POST", "/api/generator/run", bad, 400, nil)
	}
}

// Releases indexed before the language column get it once at startup, from the index alone.
func TestBackfillLang(t *testing.T) {
	e := genSetup(t)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE folders SET lang = NULL`); err != nil {
		t.Fatal(err)
	}
	n, err := db.BackfillLang(ctx, e.pool)
	if err != nil || n != 2 {
		t.Fatalf("backfill: %d, %v; want 2", n, err)
	}
	var de, fi int
	e.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE lang = 'de'), count(*) FILTER (WHERE lang = 'fi') FROM folders WHERE is_release`).Scan(&de, &fi)
	if de != 1 || fi != 1 {
		t.Fatalf("de %d, fi %d", de, fi)
	}
	if n, err := db.BackfillLang(ctx, e.pool); err != nil || n != 0 {
		t.Fatalf("second backfill: %d, %v; want 0 (done once)", n, err)
	}
}

type playlist struct {
	ID     int64          `json:"id"`
	Name   string         `json:"name"`
	Rules  map[string]any `json:"rules"`
	Tracks int            `json:"tracks"`
}

func TestPlaylists(t *testing.T) {
	e := genSetup(t)
	ctx := context.Background()
	var ids []int64
	rows, _ := e.pool.Query(ctx, `SELECT id FROM tracks ORDER BY id LIMIT 3`)
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	a, b, c := ids[0], ids[1], ids[2]
	tracksOf := func(id int64) (out []int64) {
		t.Helper()
		var p struct {
			Items []genTrack `json:"items"`
		}
		e.json("GET", "/api/playlists/"+strconv.FormatInt(id, 10)+"/tracks", nil, 200, &p)
		for _, tr := range p.Items {
			out = append(out, tr.ID)
		}
		return out
	}
	same := func(got []int64, want ...int64) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	// static: saved in its order, unknown ids left out; names are unique per user
	var st playlist
	e.json("POST", "/api/playlists", map[string]any{"name": " queue 1 ", "trackIds": []int64{c, a, b, 999999}}, 201, &st)
	if st.Name != "queue 1" || st.Tracks != 3 || st.Rules != nil || !same(tracksOf(st.ID), c, a, b) {
		t.Fatalf("static: %+v", st)
	}
	e.json("POST", "/api/playlists", map[string]any{"name": "queue 1", "trackIds": []int64{a}}, 409, nil)
	e.json("PUT", "/api/playlists/"+strconv.FormatInt(st.ID, 10)+"/tracks", map[string]any{"trackIds": []int64{b, c}}, 200, &st)
	if !same(tracksOf(st.ID), b, c) {
		t.Fatal("replace/reorder")
	}
	e.json("PUT", "/api/playlists/"+strconv.FormatInt(st.ID, 10)+"/tracks", map[string]any{"trackIds": []int64{a}, "append": true}, 200, &st)
	if st.Tracks != 3 || !same(tracksOf(st.ID), b, c, a) {
		t.Fatalf("append: %+v", st)
	}
	// a track that leaves the index leaves the playlist
	if _, err := e.pool.Exec(ctx, `DELETE FROM tracks WHERE id = $1`, c); err != nil {
		t.Fatal(err)
	}
	if !same(tracksOf(st.ID), b, a) {
		t.Fatal("removed track still listed")
	}
	e.json("PUT", "/api/playlists/"+strconv.FormatInt(st.ID, 10)+"/tracks", map[string]any{"trackIds": make([]int64, 5001)}, 400, nil)
	e.json("PATCH", "/api/playlists/"+strconv.FormatInt(st.ID, 10), map[string]any{"name": "renamed"}, 200, &st)
	e.json("PATCH", "/api/playlists/"+strconv.FormatInt(st.ID, 10), map[string]any{"rules": map[string]any{"max": 5}}, 400, nil)
	e.json("POST", "/api/playlists/"+strconv.FormatInt(st.ID, 10)+"/draw", nil, 400, nil)

	// smart: the rules, a fresh draw on every play, no tracks of its own
	var sm playlist
	e.json("POST", "/api/playlists", map[string]any{"name": "german", "rules": map[string]any{"langs": []string{"de"}, "mode": "releases", "max": 1}}, 201, &sm)
	if sm.Rules == nil || sm.Rules["mode"] != "releases" || sm.Tracks != 0 {
		t.Fatalf("smart: %+v", sm)
	}
	var d genDraw
	e.json("POST", "/api/playlists/"+strconv.FormatInt(sm.ID, 10)+"/draw", nil, 200, &d)
	if len(d.Tracks) != 3 {
		t.Fatalf("smart draw: %+v", d)
	}
	e.json("PUT", "/api/playlists/"+strconv.FormatInt(sm.ID, 10)+"/tracks", map[string]any{"trackIds": []int64{a}}, 400, nil)
	e.json("PATCH", "/api/playlists/"+strconv.FormatInt(sm.ID, 10), map[string]any{"rules": map[string]any{"langs": []string{"fi"}}}, 200, &sm)
	e.json("POST", "/api/playlists/"+strconv.FormatInt(sm.ID, 10)+"/draw", nil, 200, &d)
	if len(d.Tracks) != 2 {
		t.Fatalf("smart draw after edit: %+v", d)
	}
	e.json("POST", "/api/playlists", map[string]any{"name": "bad", "rules": map[string]any{"max": 9999}}, 400, nil)
	e.json("POST", "/api/playlists", map[string]any{"name": "both", "rules": map[string]any{}, "trackIds": []int64{a}}, 400, nil)

	var list struct {
		Items []playlist `json:"items"`
	}
	e.json("GET", "/api/playlists", nil, 200, &list)
	if len(list.Items) != 2 || list.Items[0].ID != sm.ID { // last changed first
		t.Fatalf("list: %+v", list.Items)
	}

	// another user sees none of them
	store := auth.NewStore(e.pool, 0)
	if _, err := store.CreateUser(ctx, "other", "other-password", false); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	o := *e
	o.client = &http.Client{Jar: jar}
	o.json("POST", "/api/auth/login", map[string]string{"username": "other", "password": "other-password"}, 200, nil)
	o.json("GET", "/api/playlists", nil, 200, &list)
	if len(list.Items) != 0 {
		t.Fatalf("other user lists %d playlists", len(list.Items))
	}
	o.json("GET", "/api/playlists/"+strconv.FormatInt(st.ID, 10), nil, 404, nil)
	o.json("GET", "/api/playlists/"+strconv.FormatInt(st.ID, 10)+"/tracks", nil, 404, nil)
	o.json("POST", "/api/playlists/"+strconv.FormatInt(sm.ID, 10)+"/draw", nil, 404, nil)
	o.json("PUT", "/api/playlists/"+strconv.FormatInt(st.ID, 10)+"/tracks", map[string]any{"trackIds": []int64{a}}, 404, nil)
	o.json("DELETE", "/api/playlists/"+strconv.FormatInt(st.ID, 10), nil, 404, nil)
	o.json("POST", "/api/playlists", map[string]any{"name": "renamed", "trackIds": []int64{a}}, 201, nil) // names are per user

	e.json("DELETE", "/api/playlists/"+strconv.FormatInt(st.ID, 10), nil, 200, nil)
	e.json("GET", "/api/playlists/"+strconv.FormatInt(st.ID, 10), nil, 404, nil)
}
