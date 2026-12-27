package api_test

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"image/jpeg"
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

// The online cover search: a release without a cover on the share is searched on MusicBrainz and
// the Cover Art Archive (here a fake of both), the result is remembered, "none" is not asked again,
// and the list API tells the grid what to expect (cover: known / try / none).
func TestCoverOnline(t *testing.T) {
	e := setup(t)
	e.cfg.CacheDir = t.TempDir()
	ctx := context.Background()

	var searches atomic.Int32
	var down atomic.Bool
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/ws/2/release/"):
			searches.Add(1)
			if down.Load() {
				http.Error(w, "down", 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(r.URL.Query().Get("query"), "Fabric 101") {
				fmt.Fprint(w, `{"releases":[{"id":"mb-fabric","score":100,"title":"Fabric 101"}]}`)
				return
			}
			fmt.Fprint(w, `{"releases":[]}`)
		case r.URL.Path == "/release/mb-fabric/front-500":
			w.Header().Set("Content-Type", "image/png")
			w.Write(pngOf(900, 900, color.RGBA{0, 160, 0, 255}))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(web.Close)
	e.cfg.CoverSources, e.cfg.CoverMBURL, e.cfg.CoverCAAURL = []string{"musicbrainz"}, web.URL, web.URL
	e.srv.Close() // a server that reads the config again (the online search is made in New)
	e.srv = httptest.NewServer(api.New(e.cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil).Handler())
	t.Cleanup(e.srv.Close)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	id := func(name string) int64 {
		var n int64
		if err := e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = $1`, name).Scan(&n); err != nil {
			t.Fatalf("folder %s: %v", name, err)
		}
		return n
	}
	cover := func(n int64) *string {
		var c *string
		e.pool.QueryRow(ctx, `SELECT cover FROM folders WHERE id = $1`, n).Scan(&c)
		return c
	}
	get := func(path string) (int, []byte) {
		resp := e.do("GET", path, nil, nil)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	fabric := id("Some_DJ-Fabric_101-(FABRIC101)-WEB-2018-GRP")
	selects := id("Third_DJ-Selects_Mix-WEB-2024-GRP")

	// the list says "try" before anything was looked up, and only releases (and label dirs) can have covers
	var kids page[struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Cover string `json:"cover"`
	}]
	e.json("GET", fmt.Sprintf("/api/folders/%d/children?limit=50", id("Fabric_(FABRIC)")), nil, 200, &kids)
	if len(kids.Items) == 0 || kids.Items[0].Cover != "try" {
		t.Fatalf("children before the lookup: %+v, want cover try", kids.Items)
	}
	var root int64 // the library root: its children are label dirs
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE parent_id IS NULL AND library_id = (SELECT id FROM libraries WHERE name = 'Labels')`).Scan(&root)
	var labels page[struct {
		ID    int64  `json:"id"`
		Cover string `json:"cover"`
	}]
	e.json("GET", fmt.Sprintf("/api/folders/%d/children?limit=50", root), nil, 200, &labels)
	if len(labels.Items) == 0 {
		t.Fatal("no label dirs")
	}
	for _, l := range labels.Items {
		// a label dir may show the logo of its label (label_info_test.go); with the facts off it has none
		if st, _ := get(fmt.Sprintf("/api/folders/%d/cover", l.ID)); l.Cover != "try" || st != 404 {
			t.Fatalf("a label dir has cover %q (%d), want try (404 with the facts off)", l.Cover, st)
		}
	}

	// found online: a JPEG, remembered as web:<id>, thumbnail smaller
	status, body := get(fmt.Sprintf("/api/folders/%d/cover", fabric))
	if status != 200 {
		t.Fatalf("online cover: status %d: %s", status, body)
	}
	if img, err := jpeg.Decode(bytes.NewReader(body)); err != nil || img.Bounds().Dx() != 600 {
		t.Fatalf("online cover is %v, %v; want a 600 px JPEG", img, err)
	}
	if c := cover(fabric); c == nil || *c != "web:mb-fabric" {
		t.Fatalf("remembered %v, want web:mb-fabric", c)
	}
	status, thumb := get(fmt.Sprintf("/api/folders/%d/cover?s=thumb", fabric))
	if img, err := jpeg.Decode(bytes.NewReader(thumb)); status != 200 || err != nil || img.Bounds().Dx() != 256 {
		t.Fatalf("thumbnail: status %d, %v, want a 256 px JPEG", status, err)
	}
	// from the cache now: no second search
	before := searches.Load()
	get(fmt.Sprintf("/api/folders/%d/cover", fabric))
	if searches.Load() != before {
		t.Fatal("a known cover searched again")
	}

	// nothing found online: 404, remembered as none, never asked again
	if status, _ := get(fmt.Sprintf("/api/folders/%d/cover", selects)); status != 404 {
		t.Fatalf("release without any cover: status %d, want 404", status)
	}
	if c := cover(selects); c == nil || *c != "none" {
		t.Fatalf("remembered %v, want none", c)
	}
	before = searches.Load()
	get(fmt.Sprintf("/api/folders/%d/cover", selects))
	if searches.Load() != before {
		t.Fatal("a release without cover searched again")
	}

	// the search failed (MusicBrainz busy or down): 404, kept open, but not searched again on every
	// view (an hour later)
	down.Store(true)
	other := id("Other-Album-WEB-2024-XYZ")
	before = searches.Load()
	if status, _ := get(fmt.Sprintf("/api/folders/%d/cover", other)); status != 404 || searches.Load() == before {
		t.Fatalf("failed search: status %d after %d searches, want 404 after one", status, searches.Load()-before)
	}
	if c := cover(other); c == nil || *c != "" {
		t.Fatalf("failed search remembered %v, want empty (open)", c)
	}
	before = searches.Load()
	if status, _ := get(fmt.Sprintf("/api/folders/%d/cover", other)); status != 404 || searches.Load() != before {
		t.Fatalf("after a failed search: status %d, %d searches, want 404 without a search", status, searches.Load()-before)
	}
	down.Store(false)

	// the list tells the grid
	var rels page[struct {
		ID    int64  `json:"id"`
		Cover string `json:"cover"`
	}]
	e.json("GET", "/api/releases?limit=50", nil, 200, &rels)
	state := map[int64]string{}
	for _, r := range rels.Items {
		state[r.ID] = r.Cover
	}
	if state[fabric] != "known" || state[selects] != "none" {
		t.Fatalf("list covers: fabric %q selects %q, want known / none", state[fabric], state[selects])
	}

	// on request: a later online search may find what an earlier one did not
	e.pool.Exec(ctx, `UPDATE folders SET rel_title = 'Fabric 101', rel_artist = 'Some DJ' WHERE id = $1`, selects)
	var found struct{ Found bool }
	e.json("POST", fmt.Sprintf("/api/folders/%d/cover/online", selects), map[string]string{}, 200, &found)
	if !found.Found {
		t.Fatalf("on-request search: %+v, want found", found)
	}
	if c := cover(selects); c == nil || *c != "web:mb-fabric" {
		t.Fatalf("remembered %v after the on-request search", c)
	}
	// ... but never replaces a cover the release has
	e.json("POST", fmt.Sprintf("/api/folders/%d/cover/online", selects), map[string]string{}, 409, nil)
	e.json("POST", fmt.Sprintf("/api/folders/%d/cover/online", id("Fabric_(FABRIC)")), map[string]string{}, 404, nil)
}
