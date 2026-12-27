package api_test

// Integration test: scanner + HTTP API against a real PostgreSQL.
// Runs only with PAFS_TEST_DATABASE_URL set; the database is wiped.
//   PAFS_TEST_DATABASE_URL=postgres://pafs:pafs@localhost:55432/plainaudiofs_test go test ./internal/api/

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/config"
	"plainaudiofs/internal/db"
	"plainaudiofs/internal/scanner"
)

type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	sc     *scanner.Scanner
	srv    *httptest.Server
	client *http.Client
	root   string
	cfg    *config.Config
}

func write(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func setup(t *testing.T) *env {
	url := os.Getenv("PAFS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PAFS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	rel := filepath.Join(root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")
	// not real MP3 data: taglib cannot read it, the files are still indexed by name
	write(t, filepath.Join(rel, "01-some_artist-first.mp3"), randomBytes(64<<10))
	write(t, filepath.Join(rel, "02-some_artist-second.mp3"), randomBytes(48<<10))
	write(t, filepath.Join(rel, "00-some_artist-some_title.nfo"), []byte("Label......: Label A Records\n"))
	os.MkdirAll(filepath.Join(rel, "[ZS] - ( 2F - 0.1MB - COMPLETE ) - [ZS]"), 0o755)
	month := filepath.Join(root, "mp3", "2024", "2024-10")
	write(t, filepath.Join(month, "Other-Album-WEB-2024-XYZ", "01-other-one.flac"), randomBytes(32<<10))
	os.MkdirAll(filepath.Join(month, "(incomplete)-Hidden-WEB-2024-X"), 0o755)
	// label aliases: an NFO label and a [ZS] label land on the label folder Fabric_(FABRIC)
	write(t, filepath.Join(root, "labels", "Fabric_(FABRIC)", "Some_DJ-Fabric_101-(FABRIC101)-WEB-2018-GRP", "01-some_dj-intro.mp3"), randomBytes(8<<10))
	orig := filepath.Join(month, "Other_DJ-Originals_Mix-(FO001)-WEB-2024-GRP")
	write(t, filepath.Join(orig, "01-other_dj-mix.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(orig, "00-other_dj-originals_mix.nfo"), []byte("  Label.......: fabric Originals\n"))
	sel := filepath.Join(month, "Third_DJ-Selects_Mix-WEB-2024-GRP")
	write(t, filepath.Join(sel, "01-third_dj-mix.mp3"), randomBytes(8<<10))
	os.MkdirAll(filepath.Join(sel, "[ZS] - ( Label - fabric SELECTS ) - [ZS]"), 0o755)
	// second root of the label library (merged): the same label folder, another release, genre only from [ZS]
	merged := filepath.Join(root, "labels_b", "Label_A_(LA)", "Merged_Artist-Second_Root-(LA009)-WEB-2023-GRP")
	write(t, filepath.Join(merged, "01-merged_artist-one.mp3"), randomBytes(24<<10))
	os.MkdirAll(filepath.Join(merged, "[ZS] - ( 1F - 0.1MB - COMPLETE - Techno 2023 ) - [ZS]"), 0o755)
	// "_" folders on the label level are not labels and stay hidden (like _incoming)
	write(t, filepath.Join(root, "labels", "_incoming", "Dupe-Release-(LA001)-WEB-2024-GRP", "01-dupe.mp3"), randomBytes(8<<10))
	aliases := filepath.Join(root, "label-aliases.txt")
	write(t, aliases, []byte("; label name=folder name or code\r\nfabric Originals=FABRIC\r\nFabric Selects=fabric\r\n"))

	cfg := &config.Config{
		Libraries:      []config.Library{{Name: "Labels", Roots: []string{filepath.Join(root, "labels"), filepath.Join(root, "labels_b")}, LabelDirs: true}, {Name: "Months", Roots: []string{filepath.Join(root, "mp3")}}},
		HideDirs:       regexp.MustCompile(`^\[|^\(incomplete\)`),
		DirConcurrency: 4, TagWorkers: 2, BatchSize: 1, AuthMode: "users", SessionTTL: time.Hour,
		SortArticles: []string{"the"}, LabelAliases: aliases,
	}
	if err := db.SyncLibraries(ctx, pool, cfg.Libraries); err != nil {
		t.Fatal(err)
	}
	sc := scanner.New(cfg, pool)
	if err := sc.Run(ctx, scanner.Full); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(pool, time.Hour)
	if _, err := store.CreateUser(ctx, "tester", "tester-password", true); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(cfg, pool, store, sc, nil).Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &env{t: t, pool: pool, sc: sc, srv: srv, client: &http.Client{Jar: jar}, root: root, cfg: cfg}
}

func (e *env) do(method, path string, body any, hdr map[string]string) *http.Response {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, r)
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("X-Pafs", "1")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func (e *env) json(method, path string, body any, want int, out any) {
	e.t.Helper()
	resp := e.do(method, path, body, nil)
	defer resp.Body.Close()
	if resp.StatusCode != want {
		b, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, want, b)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			e.t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
}

type folder struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	Library     string  `json:"library"`
	IsRelease   bool    `json:"isRelease"`
	Label       *string `json:"label"`
	Catno       *string `json:"catno"`
	RelTracks   int     `json:"relTracks"`
	Series      string  `json:"series"`
	SeriesKey   string  `json:"seriesKey"`
	Episode     int     `json:"episode"`
	LibraryKind string  `json:"libraryKind"`
}

type track struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
}

type page[T any] struct {
	Items []T     `json:"items"`
	Next  *string `json:"next"`
	Total *int64  `json:"total"`
}

func TestAPI(t *testing.T) {
	e := setup(t)

	// auth and CSRF
	e.json("GET", "/api/libraries", nil, 401, nil)
	if resp := e.do("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, map[string]string{"X-Pafs": ""}); resp.StatusCode != 403 {
		t.Fatalf("login without X-Pafs: %d, want 403", resp.StatusCode)
	}
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "wrong-password"}, 401, nil)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	// releases: all found, label from the label folder, pagination with limit=1 visits all
	var seen []folder
	cursor := ""
	for i := 0; i < 10; i++ {
		var p page[folder]
		e.json("GET", "/api/releases?limit=1"+cursor, nil, 200, &p)
		seen = append(seen, p.Items...)
		if p.Next == nil {
			break
		}
		cursor = "&cursor=" + *p.Next
	}
	if len(seen) != 6 {
		t.Fatalf("releases: got %d, want 6: %+v", len(seen), seen)
	}
	var rel folder
	for _, f := range seen {
		if strings.HasPrefix(f.Name, "Some_Artist") {
			rel = f
		}
		if strings.Contains(f.Name, "_DJ-") && (f.Label == nil || *f.Label != "Fabric") {
			t.Errorf("%s: label %+v, want Fabric (label folder, NFO and [ZS] via alias)", f.Name, f)
		}
	}
	if rel.Label == nil || *rel.Label != "Label A" || rel.Catno == nil || *rel.Catno != "LA001" || rel.RelTracks != 2 {
		t.Fatalf("release metadata wrong: %+v", rel)
	}
	var lbls page[struct {
		Name     string  `json:"name"`
		Code     *string `json:"code"`
		Releases int     `json:"releases"`
	}]
	e.json("GET", "/api/labels", nil, 200, &lbls)
	if len(lbls.Items) != 2 {
		t.Fatalf("labels: %+v, want Fabric and Label A", lbls.Items)
	}
	if l := lbls.Items[0]; l.Name != "Fabric" || l.Code == nil || *l.Code != "FABRIC" || l.Releases != 3 {
		t.Fatalf("aliased label: %+v", l)
	}

	// merged library: Label_A_(LA) exists in both roots and is one folder with releases from both
	var libs []struct {
		Name         string `json:"name"`
		RootFolderID int64  `json:"rootFolderId"`
	}
	e.json("GET", "/api/libraries", nil, 200, &libs)
	var labelsRoot int64
	for _, l := range libs {
		if l.Name == "Labels" {
			labelsRoot = l.RootFolderID
		}
	}
	var lc page[folder]
	e.json("GET", fmt.Sprintf("/api/folders/%d/children", labelsRoot), nil, 200, &lc)
	var labelA int64
	for _, f := range lc.Items {
		if f.Name == "Label_A_(LA)" {
			if labelA != 0 {
				t.Fatal("Label_A_(LA) listed twice")
			}
			labelA = f.ID
		}
	}
	var ac page[folder]
	e.json("GET", fmt.Sprintf("/api/folders/%d/children", labelA), nil, 200, &ac)
	if len(ac.Items) != 2 {
		t.Fatalf("merged label folder: %d releases, want 2 (one per root): %+v", len(ac.Items), ac.Items)
	}
	var mt page[track]
	e.json("GET", fmt.Sprintf("/api/folders/%d/tracks", ac.Items[0].ID), nil, 200, &mt)
	mfile, _ := os.ReadFile(filepath.Join(e.root, "labels_b", "Label_A_(LA)", "Merged_Artist-Second_Root-(LA009)-WEB-2023-GRP", "01-merged_artist-one.mp3"))
	resp0 := e.do("GET", fmt.Sprintf("/api/stream/%d", mt.Items[0].ID), nil, nil)
	mgot, _ := io.ReadAll(resp0.Body)
	resp0.Body.Close()
	if !bytes.Equal(mgot, mfile) {
		t.Fatalf("stream from the second root: %d bytes, want %d", len(mgot), len(mfile))
	}
	// genre from the [ZS] dir, filter chips, genre list, A-Z index
	var genres []struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d/genres", labelA), nil, 200, &genres)
	if len(genres) != 1 || genres[0].Name != "Techno" || genres[0].Count != 1 {
		t.Fatalf("folder genres: %+v", genres)
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d/children?genre=Techno", labelA), nil, 200, &ac)
	if len(ac.Items) != 1 || ac.Total == nil || *ac.Total != 1 {
		t.Fatalf("genre filter: %+v", ac)
	}
	// play all with a genre chip: only the tracks of those releases
	type played struct {
		ID        int64 `json:"id"`
		ReleaseID int64 `json:"releaseId"`
	}
	var all, techno []played
	e.json("GET", fmt.Sprintf("/api/folders/%d/all-tracks", labelA), nil, 200, &all)
	e.json("GET", fmt.Sprintf("/api/folders/%d/all-tracks?genre=Techno", labelA), nil, 200, &techno)
	if len(techno) == 0 || len(techno) >= len(all) {
		t.Fatalf("all tracks with genre: %d of %d", len(techno), len(all))
	}
	for _, tr := range techno {
		if tr.ReleaseID != ac.Items[0].ID {
			t.Fatalf("all tracks with genre: track %d of release %d, want %d", tr.ID, tr.ReleaseID, ac.Items[0].ID)
		}
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d/all-tracks?genre=Nope", labelA), nil, 200, &techno)
	if len(techno) != 0 {
		t.Fatalf("all tracks with unknown genre: %d", len(techno))
	}
	e.json("GET", "/api/genres", nil, 200, &genres)
	if len(genres) != 1 || genres[0].Name != "Techno" {
		t.Fatalf("genres: %+v", genres)
	}
	e.json("GET", "/api/genres/releases?name=Techno", nil, 200, &ac)
	if len(ac.Items) != 1 {
		t.Fatalf("genre releases: %+v", ac)
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d/index", labelA), nil, 200, &genres)
	if len(genres) != 2 || genres[0].Name != "M" || genres[1].Name != "S" {
		t.Fatalf("A-Z index: %+v", genres)
	}

	// tracks + range streaming
	var tp page[track]
	e.json("GET", fmt.Sprintf("/api/folders/%d/tracks", rel.ID), nil, 200, &tp)
	if len(tp.Items) != 2 || tp.Items[0].Filename != "01-some_artist-first.mp3" {
		t.Fatalf("tracks: %+v", tp.Items)
	}
	tr := tp.Items[0]
	file, _ := os.ReadFile(filepath.Join(e.root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP", tr.Filename))
	resp := e.do("GET", fmt.Sprintf("/api/stream/%d", tr.ID), nil, map[string]string{"Range": "bytes=1000-1999"})
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes 1000-1999/%d", len(file)) || !bytes.Equal(got, file[1000:2000]) {
		t.Fatalf("range: status %d, Content-Range %q, %d bytes", resp.StatusCode, resp.Header.Get("Content-Range"), len(got))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "audio/mpeg" {
		t.Fatalf("content type %q", ct)
	}
	resp = e.do("GET", fmt.Sprintf("/api/stream/%d", tr.ID), nil, map[string]string{"Range": fmt.Sprintf("bytes=%d-", len(file)+10)})
	resp.Body.Close()
	if resp.StatusCode != 416 {
		t.Fatalf("unsatisfiable range: %d", resp.StatusCode)
	}
	resp = e.do("GET", "/api/stream/999999", nil, nil)
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("unknown track: %d", resp.StatusCode)
	}

	// search over folder names and file names
	var sr struct {
		Releases page[folder] `json:"releases"`
		Tracks   page[track]  `json:"tracks"`
	}
	e.json("GET", "/api/search?q=some%20title", nil, 200, &sr)
	if len(sr.Releases.Items) != 1 || sr.Tracks.Total == nil || *sr.Tracks.Total != 2 {
		t.Fatalf("search: releases %d, tracks %v", len(sr.Releases.Items), sr.Tracks.Total)
	}
	e.json("GET", "/api/search?q=hidden", nil, 200, &sr)
	if len(sr.Releases.Items) != 0 {
		t.Fatal("(incomplete) folder must be hidden")
	}

	// favorites
	e.json("PUT", fmt.Sprintf("/api/favorites/folders/%d", rel.ID), nil, 200, nil)
	e.json("PUT", fmt.Sprintf("/api/favorites/tracks/%d", tr.ID), nil, 200, nil)
	var ids struct{ Folders, Tracks []int64 }
	e.json("GET", "/api/favorites/ids", nil, 200, &ids)
	if len(ids.Folders) != 1 || len(ids.Tracks) != 1 {
		t.Fatalf("favorites: %+v", ids)
	}
	e.json("DELETE", fmt.Sprintf("/api/favorites/tracks/%d", tr.ID), nil, 200, nil)
	e.json("GET", "/api/favorites/ids", nil, 200, &ids)
	if len(ids.Tracks) != 0 {
		t.Fatal("track favorite not removed")
	}

	// rescan: a deleted file disappears, a new release appears
	os.Remove(filepath.Join(e.root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP", "02-some_artist-second.mp3"))
	write(t, filepath.Join(e.root, "labels", "Label_A_(LA)", "New-Release-(LA002)-WEB-2025-GRP", "01-new-track.mp3"), randomBytes(16<<10))
	if err := e.sc.Run(context.Background(), scanner.Quick); err != nil {
		t.Fatal(err)
	}
	st := e.sc.Status()
	if st.Removed != 1 || st.Added != 1 {
		t.Fatalf("rescan: added %d removed %d, want 1/1", st.Added, st.Removed)
	}
	var lp page[folder]
	e.json("GET", "/api/releases", nil, 200, &lp)
	if len(lp.Items) != 7 {
		t.Fatalf("after rescan: %d releases, want 7", len(lp.Items))
	}

	// an unmounted share (empty root) must not wipe the index
	labels := filepath.Join(e.root, "labels")
	os.RemoveAll(labels)
	os.MkdirAll(labels, 0o755)
	if err := e.sc.Run(context.Background(), scanner.Quick); err != nil {
		t.Fatal(err)
	}
	e.json("GET", "/api/releases", nil, 200, &lp)
	if len(lp.Items) != 7 {
		t.Fatalf("empty root wiped the index: %d releases left", len(lp.Items))
	}
	if st := e.sc.Status(); st.Removed != 0 {
		t.Fatalf("offline root: %d tracks removed, want 0", st.Removed)
	}
}
