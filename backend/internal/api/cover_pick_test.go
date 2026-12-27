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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
)

// Another cover picked by the admin: the images of the release dir and the online candidates,
// previews through the server, the pick stored like a found cover; other users may not.
func TestCoverPick(t *testing.T) {
	e := setup(t)
	e.cfg.CacheDir = t.TempDir()
	ctx := context.Background()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/ws/2/release/"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"releases":[{"id":"mb-1","score":100,"title":"Some Title","date":"2024","release-group":{"id":"rg-1"}}]}`)
		case r.URL.Path == "/release/mb-1/front-500":
			w.Header().Set("Content-Type", "image/png")
			w.Write(pngOf(700, 700, color.RGBA{200, 0, 0, 255}))
		default:
			http.NotFound(w, r) // the release group has no cover
		}
	}))
	t.Cleanup(web.Close)
	e.cfg.CoverSources, e.cfg.CoverMBURL, e.cfg.CoverCAAURL = []string{"musicbrainz"}, web.URL, web.URL
	e.srv.Close()
	e.srv = httptest.NewServer(api.New(e.cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil).Handler())
	t.Cleanup(e.srv.Close)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	dir := filepath.Join(e.root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")
	write(t, filepath.Join(dir, "front.png"), pngOf(400, 400, color.RGBA{0, 0, 200, 255}))
	write(t, filepath.Join(dir, "back.png"), pngOf(400, 400, color.RGBA{0, 200, 0, 255}))
	var rel int64
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Some_Artist-Some_Title-(LA001)-WEB-2024-GRP'`).Scan(&rel)
	// the automatic choice: the front
	if resp := e.do("GET", fmt.Sprintf("/api/folders/%d/cover", rel), nil, nil); resp.StatusCode != 200 {
		t.Fatalf("cover: %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	type item struct {
		ID      string `json:"id"`
		Source  string `json:"source"`
		Title   string `json:"title"`
		Current bool   `json:"current"`
	}
	var res struct {
		Items    []item   `json:"items"`
		Problems []string `json:"problems"`
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d/cover/candidates", rel), nil, 200, &res)
	var got []string
	byTitle := map[string]item{}
	for _, it := range res.Items {
		got = append(got, it.Source+":"+it.Title)
		byTitle[it.Title] = it
	}
	if len(res.Items) != 4 || !byTitle["front.png"].Current || byTitle["back.png"].Current || byTitle["Some Title 2024"].Source != "musicbrainz" {
		t.Fatalf("candidates: %v %+v", got, res)
	}

	// previews: the online one through the server, the release group without image is a 404
	preview := func(id string) (int, []byte) {
		resp := e.do("GET", "/api/cover-picks/"+id, nil, nil)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	if st, b := preview(byTitle["Some Title 2024"].ID); st != 200 || !bytes.HasPrefix(b, []byte("\xff\xd8")) {
		t.Fatalf("online preview: %d", st)
	}
	if st, _ := preview(byTitle["Some Title (release group)"].ID); st != 404 {
		t.Fatalf("preview without image: %d", st)
	}

	// pick the online one: the cover is red now
	e.json("POST", fmt.Sprintf("/api/folders/%d/cover/pick", rel), map[string]string{"pick": byTitle["Some Title 2024"].ID}, 200, nil)
	var choice string
	e.pool.QueryRow(ctx, `SELECT cover FROM folders WHERE id = $1`, rel).Scan(&choice)
	if choice != "web:mb-1" {
		t.Fatalf("stored choice: %q", choice)
	}
	resp := e.do("GET", fmt.Sprintf("/api/folders/%d/cover", rel), nil, nil)
	img, err := jpeg.Decode(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if r, g, b, _ := img.At(10, 10).RGBA(); r>>8 < 150 || g>>8 > 60 || b>>8 > 60 {
		t.Fatalf("picked cover is not the red one: %d %d %d", r>>8, g>>8, b>>8)
	}
	// and back to the back side from the folder
	e.json("POST", fmt.Sprintf("/api/folders/%d/cover/pick", rel), map[string]string{"pick": byTitle["back.png"].ID}, 200, nil)
	e.pool.QueryRow(ctx, `SELECT cover FROM folders WHERE id = $1`, rel).Scan(&choice)
	if choice != "file:0/back.png" {
		t.Fatalf("stored choice: %q", choice)
	}

	// only admins
	e.json("POST", "/api/admin/users", map[string]any{"username": "anna", "password": "anna-password", "isAdmin": false}, 201, nil)
	e.json("POST", "/api/auth/logout", nil, 200, nil)
	e.json("POST", "/api/auth/login", map[string]string{"username": "anna", "password": "anna-password"}, 200, nil)
	e.json("GET", fmt.Sprintf("/api/folders/%d/cover/candidates", rel), nil, 403, nil)
}
