package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
)

// Facts about album and artist: the release found on MusicBrainz by catalog number, the intros
// from Wikipedia through Wikidata, the answer kept in release_info (asked once).
func TestReleaseInfo(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var calls atomic.Int32
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/ws/2/release/":
			if !strings.Contains(r.URL.Query().Get("query"), `catno:"LA001"`) {
				fmt.Fprint(w, `{"releases":[]}`)
				return
			}
			fmt.Fprint(w, `{"releases":[{"id":"11111111-1111-1111-1111-111111111111","score":100,"title":"Some Title","label-info":[{"catalog-number":"LA001"}]}]}`)
		case r.URL.Path == "/ws/2/release/11111111-1111-1111-1111-111111111111":
			fmt.Fprint(w, `{"title":"Some Title","date":"2024-03-01","country":"DE","label-info":[{"label":{"name":"Label A Records"}}],
				"artist-credit":[{"artist":{"id":"22222222-2222-2222-2222-222222222222","name":"Some Artist"}}],
				"release-group":{"id":"33333333-3333-3333-3333-333333333333"},
				"relations":[{"type":"discogs","url":{"resource":"https://www.discogs.com/release/1"}}],"genres":[{"name":"techno","count":3}]}`)
		case r.URL.Path == "/ws/2/release-group/33333333-3333-3333-3333-333333333333":
			fmt.Fprint(w, `{"title":"Some Title","first-release-date":"2023","primary-type":"Album",
				"relations":[{"type":"wikidata","url":{"resource":"https://www.wikidata.org/wiki/Q1"}}]}`)
		case r.URL.Path == "/ws/2/artist/22222222-2222-2222-2222-222222222222":
			fmt.Fprint(w, `{"name":"Some Artist","type":"Person","area":{"name":"Germany"},"life-span":{"begin":"1980"},
				"relations":[{"type":"wikidata","url":{"resource":"https://www.wikidata.org/wiki/Q2"}},{"type":"official homepage","url":{"resource":"https://some-artist.example"}}]}`)
		case r.URL.Path == "/wiki/Special:EntityData/Q1.json":
			fmt.Fprint(w, `{"entities":{"Q1":{"sitelinks":{"enwiki":{"title":"Some Title (album)"}}}}}`)
		case r.URL.Path == "/wiki/Special:EntityData/Q2.json":
			fmt.Fprint(w, `{"entities":{"Q2":{"sitelinks":{"enwiki":{"title":"Some Artist"}}}}}`)
		case r.URL.Path == "/api/rest_v1/page/summary/Some_Title_(album)":
			fmt.Fprint(w, `{"type":"standard","extract":"Some Title is an album.","content_urls":{"desktop":{"page":"https://en.wikipedia.org/wiki/Some_Title"}}}`)
		case r.URL.Path == "/api/rest_v1/page/summary/Some_Artist":
			fmt.Fprint(w, `{"type":"standard","extract":"Some Artist is a producer.","content_urls":{"desktop":{"page":"https://en.wikipedia.org/wiki/Some_Artist"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(web.Close)
	e.cfg.InfoOnline, e.cfg.CoverMBURL, e.cfg.InfoWikidataURL, e.cfg.InfoWikipediaURL = true, web.URL, web.URL, web.URL
	e.srv.Close()
	e.srv = httptest.NewServer(api.New(e.cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil).Handler())
	t.Cleanup(e.srv.Close)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	var rel int64
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Some_Artist-Some_Title-(LA001)-WEB-2024-GRP'`).Scan(&rel)
	type text struct{ Text, Source, URL string }
	type link struct{ Name, URL string }
	var info struct {
		Album *struct {
			Title, Date, FirstDate, Type, Country string
			Labels, Genres                        []string
			Summary                               *text
			Links                                 []link
		}
		Artist *struct {
			Name, Type, Area, Begin string
			Summary                 *text
			Links                   []link
		}
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d/info", rel), nil, 200, &info)
	a, ar := info.Album, info.Artist
	if a == nil || a.Date != "2024-03-01" || a.FirstDate != "2023" || a.Type != "Album" || len(a.Labels) != 1 || a.Genres[0] != "techno" ||
		a.Summary == nil || a.Summary.Text != "Some Title is an album." || len(a.Links) != 1 || a.Links[0].Name != "discogs" {
		t.Fatalf("album: %+v", a)
	}
	if ar == nil || ar.Name != "Some Artist" || ar.Area != "Germany" || ar.Summary == nil || ar.Summary.Source != "wikipedia" ||
		len(ar.Links) != 1 || ar.Links[0].Name != "website" {
		t.Fatalf("artist: %+v", ar)
	}

	// stored: no second round of requests
	n := calls.Load()
	e.json("GET", fmt.Sprintf("/api/folders/%d/info", rel), nil, 200, &info)
	if calls.Load() != n || info.Album == nil {
		t.Fatalf("info asked again: %d -> %d", n, calls.Load())
	}

	// a release MusicBrainz does not know: {}
	var other int64
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Merged_Artist-Second_Root-(LA009)-WEB-2023-GRP'`).Scan(&other)
	var empty map[string]any
	e.json("GET", fmt.Sprintf("/api/folders/%d/info", other), nil, 200, &empty)
	if len(empty) != 0 {
		t.Fatalf("unknown release: %v", empty)
	}

	// old facts: shown at once, looked up again in the background
	e.pool.Exec(ctx, `UPDATE release_info SET info = '{"album":{"title":"Old"}}', fetched_at = now() - interval '31 days' WHERE folder_id = $1`, rel)
	var old struct{ Album *struct{ Title string } }
	e.json("GET", fmt.Sprintf("/api/folders/%d/info", rel), nil, 200, &old)
	if old.Album == nil || old.Album.Title != "Old" {
		t.Fatalf("old facts: %+v", old.Album)
	}
	var at time.Time
	for i := 0; i < 200; i++ {
		if e.pool.QueryRow(ctx, `SELECT fetched_at FROM release_info WHERE folder_id = $1`, rel).Scan(&at); time.Since(at) < time.Hour {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d/info", rel), nil, 200, &old)
	if time.Since(at) > time.Hour || old.Album == nil || old.Album.Title == "Old" {
		t.Fatalf("facts after the background lookup: %+v (stored %v)", old.Album, at)
	}
}
