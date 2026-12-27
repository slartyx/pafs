package api_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
)

// Facts and logo of a label: MusicBrainz finds the label through a catalog number of its releases,
// Wikidata names the logo on Commons and the Wikipedia article, Discogs adds the parent label; the
// label folder shows the logo as its cover. A label nobody knows: {} and no logo.
func TestLabelInfo(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	logo := image.NewNRGBA(image.Rect(0, 0, 40, 20)) // a wide logo with a transparent background
	for x := 5; x < 35; x++ {
		logo.Set(x, 10, color.NRGBA{A: 255})
	}
	var logoPNG bytes.Buffer
	png.Encode(&logoPNG, logo)
	var calls atomic.Int32
	var mbDown atomic.Bool
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if mbDown.Load() {
			switch {
			case strings.HasPrefix(r.URL.Path, "/ws/2/"):
				http.Error(w, "down", 500)
			case r.URL.Path == "/database/search":
				fmt.Fprintf(w, `{"results":[{"id":88,"title":%q}]}`, r.URL.Query().Get("q"))
			case r.URL.Path == "/labels/88":
				fmt.Fprint(w, `{"name":"Discogs Label","profile":"From Discogs."}`)
			default:
				http.NotFound(w, r)
			}
			return
		}
		q := r.URL.Query().Get("query")
		switch {
		case r.URL.Path == "/ws/2/release/" && strings.Contains(q, `catno:"LA001"`):
			fmt.Fprint(w, `{"releases":[{"id":"11111111-1111-1111-1111-111111111111","score":100,
				"label-info":[{"catalog-number":"LA001","label":{"id":"44444444-4444-4444-4444-444444444444","name":"Label A Records"}}]}]}`)
		case r.URL.Path == "/ws/2/release/":
			fmt.Fprint(w, `{"releases":[]}`)
		case r.URL.Path == "/ws/2/label/":
			fmt.Fprint(w, `{"labels":[{"id":"55555555-5555-5555-5555-555555555555","name":"Fabric London","score":100}]}`)
		case r.URL.Path == "/ws/2/label/44444444-4444-4444-4444-444444444444":
			fmt.Fprint(w, `{"name":"Label A Records","type":"Original Production","label-code":1234,"area":{"name":"Germany"},
				"life-span":{"begin":"1999"},"genres":[{"name":"techno","count":2}],
				"relations":[{"type":"wikidata","url":{"resource":"https://www.wikidata.org/wiki/Q3"}},
					{"type":"discogs","url":{"resource":"https://www.discogs.com/label/77-Label-A"}},
					{"type":"official homepage","url":{"resource":"https://label-a.example"}}]}`)
		case r.URL.Path == "/wiki/Special:EntityData/Q3.json":
			fmt.Fprint(w, `{"entities":{"Q3":{"sitelinks":{"enwiki":{"title":"Label A Records"}},
				"claims":{"P154":[{"mainsnak":{"datavalue":{"value":"Label A logo.png"}}}]}}}}`)
		case r.URL.Path == "/api/rest_v1/page/summary/Label_A_Records":
			fmt.Fprint(w, `{"type":"standard","extract":"Label A Records is a label.","content_urls":{"desktop":{"page":"https://en.wikipedia.org/wiki/Label_A_Records"}}}`)
		case r.URL.Path == "/wiki/Special:FilePath/Label_A_logo.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(logoPNG.Bytes())
		case r.URL.Path == "/labels/77":
			fmt.Fprint(w, `{"name":"Label A","profile":"[b]German[/b] label run by [a=Some Artist].","uri":"https://www.discogs.com/label/77-Label-A",
				"parent_label":{"name":"Big Group (2)"}}`)
		case r.URL.Path == "/database/search":
			fmt.Fprint(w, `{"results":[{"id":9,"title":"Fabric (2)"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(web.Close)
	c := e.cfg
	c.InfoOnline, c.CoverMBURL, c.InfoWikidataURL, c.InfoWikipediaURL, c.InfoCommonsURL = true, web.URL, web.URL, web.URL, web.URL
	c.CoverDiscogsURL, c.CoverDiscogsToken, c.CacheDir = web.URL, "token", t.TempDir()
	e.srv.Close()
	e.srv = httptest.NewServer(api.New(e.cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil).Handler())
	t.Cleanup(e.srv.Close)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	var labelA, dirA, dirFabric int64
	e.pool.QueryRow(ctx, `SELECT id FROM labels WHERE name = 'Label A'`).Scan(&labelA)
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Label_A_(LA)'`).Scan(&dirA)
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Fabric_(FABRIC)'`).Scan(&dirFabric)
	type folder struct {
		LabelID *int64
		Cover   string
	}
	var f folder
	e.json("GET", fmt.Sprintf("/api/folders/%d", dirA), nil, 200, &f)
	if f.LabelID == nil || *f.LabelID != labelA || f.Cover != "try" {
		t.Fatalf("label folder before the lookup: %+v (label %d)", f, labelA)
	}

	// the label folder's cover is the logo: a white square with the logo in it
	img := func(path string, side int) {
		t.Helper()
		resp := e.do("GET", path, nil, nil)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
		}
		m, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil || m.Bounds().Dx() != side || m.Bounds().Dy() != side {
			t.Fatalf("%s: %v %v", path, err, m.Bounds())
		}
		if r, g, b, _ := m.At(2, 2).RGBA(); r>>8 < 240 || g>>8 < 240 || b>>8 < 240 {
			t.Fatalf("%s: corner not white", path)
		}
	}
	img(fmt.Sprintf("/api/folders/%d/cover", dirA), 600)
	img(fmt.Sprintf("/api/folders/%d/cover?s=thumb", dirA), 256)
	img(fmt.Sprintf("/api/labels/%d/logo", labelA), 600)

	type text struct{ Text, Source, URL string }
	var info struct {
		Name, Type, Area, Begin, Parent, MBID string
		LabelCode                             int
		Genres                                []string
		Summary                               *text
		Links                                 []struct{ Name, URL string }
	}
	e.json("GET", fmt.Sprintf("/api/labels/%d/info", labelA), nil, 200, &info)
	if info.Name != "Label A Records" || info.Type != "Original Production" || info.LabelCode != 1234 || info.Area != "Germany" ||
		info.Begin != "1999" || info.Parent != "Big Group" || info.Summary == nil || info.Summary.Text != "Label A Records is a label." ||
		len(info.Genres) != 1 || len(info.Links) != 2 || info.Links[0].Name != "discogs" || info.Links[1].Name != "website" {
		t.Fatalf("label info: %+v", info)
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d", dirA), nil, 200, &f)
	if f.Cover != "known" {
		t.Fatalf("label folder after the lookup: %+v", f)
	}

	// stored and cached: no second round of requests
	n := calls.Load()
	e.json("GET", fmt.Sprintf("/api/labels/%d/info", labelA), nil, 200, &info)
	img(fmt.Sprintf("/api/folders/%d/cover", dirA), 600)
	if calls.Load() != n {
		t.Fatalf("asked again: %d -> %d", n, calls.Load())
	}

	// a label MusicBrainz names otherwise and Discogs only has a namesake of: {}, no logo
	var empty map[string]any
	e.json("GET", fmt.Sprintf("/api/folders/%d", dirFabric), nil, 200, &f)
	e.json("GET", fmt.Sprintf("/api/labels/%d/info", *f.LabelID), nil, 200, &empty)
	if len(empty) != 0 {
		t.Fatalf("unknown label: %v", empty)
	}
	if resp := e.do("GET", fmt.Sprintf("/api/folders/%d/cover", dirFabric), nil, nil); resp.StatusCode != 404 {
		t.Fatalf("label without logo: %d", resp.StatusCode)
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d", dirFabric), nil, 200, &f)
	if f.Cover != "none" {
		t.Fatalf("label folder without logo: %+v", f)
	}

	// MusicBrainz down: a label whose lookup failed before shows what Discogs knows until the next
	// try; a label found before keeps its facts
	fabric := *f.LabelID
	mbDown.Store(true)
	e.pool.Exec(ctx, `UPDATE label_info SET ok = false, fetched_at = now() - interval '2 hours' WHERE label_id = $1`, fabric)
	e.pool.Exec(ctx, `UPDATE label_info SET fetched_at = now() - interval '31 days' WHERE label_id = $1`, labelA)
	var partial, kept struct {
		Name    string
		Summary *text
	}
	// old facts come at once ({} here), the new lookup runs in the background
	var old map[string]any
	e.json("GET", fmt.Sprintf("/api/labels/%d/info", fabric), nil, 200, &old)
	if len(old) != 0 {
		t.Fatalf("old facts: %v", old)
	}
	for i := 0; i < 100 && partial.Summary == nil; i++ {
		time.Sleep(50 * time.Millisecond)
		e.json("GET", fmt.Sprintf("/api/labels/%d/info", fabric), nil, 200, &partial)
	}
	var good bool
	e.pool.QueryRow(ctx, `SELECT ok FROM label_info WHERE label_id = $1`, fabric).Scan(&good)
	if partial.Summary == nil || partial.Summary.Text != "From Discogs." || good {
		t.Fatalf("musicbrainz down, discogs: %+v (ok %v, want false: tried again)", partial, good)
	}
	e.json("GET", fmt.Sprintf("/api/labels/%d/info", labelA), nil, 200, &kept)
	good = true
	for i := 0; good && i < 200; i++ { // until the background lookup has stored its failure
		time.Sleep(50 * time.Millisecond)
		e.pool.QueryRow(ctx, `SELECT ok FROM label_info WHERE label_id = $1`, labelA).Scan(&good)
	}
	kept.Summary = nil
	e.json("GET", fmt.Sprintf("/api/labels/%d/info", labelA), nil, 200, &kept)
	if kept.Name != "Label A Records" || kept.Summary == nil || kept.Summary.Text != "Label A Records is a label." {
		t.Fatalf("musicbrainz down, facts found before: %+v", kept)
	}
	mbDown.Store(false)

	// releases keep their own covers and no label id of a folder
	var rel folder
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Some_Artist-Some_Title-(LA001)-WEB-2024-GRP'`).Scan(&dirA)
	e.json("GET", fmt.Sprintf("/api/folders/%d", dirA), nil, 200, &rel)
	if rel.LabelID == nil || *rel.LabelID != labelA || rel.Cover == "known" {
		t.Fatalf("release: %+v", rel)
	}
}
