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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plainaudiofs/internal/scanner"
)

// A cover added by hand: an image as the body, kept in the database (a cleared cache and a
// changed dir keep it), image URLs only from public hosts, no non-images; admins only.
func TestCoverUpload(t *testing.T) {
	e := setup(t)
	e.cfg.CacheDir = t.TempDir()
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	ctx := context.Background()
	var rel int64
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Some_Artist-Some_Title-(LA001)-WEB-2024-GRP'`).Scan(&rel)
	upload := func(body []byte, ctype string) (int, string) {
		req, _ := http.NewRequest("POST", e.srv.URL+fmt.Sprintf("/api/folders/%d/cover/upload", rel), bytes.NewReader(body))
		req.Header.Set("Content-Type", ctype)
		req.Header.Set("X-Pafs", "1")
		resp, err := e.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	red := func() bool {
		resp := e.do("GET", fmt.Sprintf("/api/folders/%d/cover?v=%d", rel, time.Now().UnixNano()), nil, nil)
		defer resp.Body.Close()
		img, err := jpeg.Decode(resp.Body)
		if err != nil {
			return false
		}
		r, g, b, _ := img.At(5, 5).RGBA()
		return r>>8 > 150 && g>>8 < 60 && b>>8 < 60
	}

	if st, b := upload(pngOf(300, 300, color.RGBA{220, 0, 0, 255}), "image/png"); st != 200 {
		t.Fatalf("upload: %d %s", st, b)
	}
	var choice string
	e.pool.QueryRow(ctx, `SELECT cover FROM folders WHERE id = $1`, rel).Scan(&choice)
	if !strings.HasPrefix(choice, "upload:") || !red() {
		t.Fatalf("after upload: %q", choice)
	}
	// browsers ask again every time: a changed cover shows at once (not after a day)
	resp := e.do("GET", fmt.Sprintf("/api/folders/%d/cover", rel), nil, nil)
	resp.Body.Close()
	if cc := resp.Header.Get("Cache-Control"); cc != "private, no-cache" {
		t.Fatalf("Cache-Control: %q", cc)
	}

	// the cache is gone and the dir changed (a scan resets the cover choice otherwise): still there
	os.RemoveAll(filepath.Join(e.cfg.CacheDir, "covers"))
	dir := filepath.Join(e.root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")
	write(t, filepath.Join(dir, "new.nfo"), []byte("x"))
	future := time.Now().Add(time.Hour)
	os.Chtimes(dir, future, future)
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	var mtime time.Time
	e.pool.QueryRow(ctx, `SELECT cover, dir_mtime FROM folders WHERE id = $1`, rel).Scan(&choice, &mtime)
	if mtime.Before(future.Add(-time.Second)) {
		t.Fatalf("the scan did not see the changed dir: %v", mtime)
	}
	if !strings.HasPrefix(choice, "upload:") || !red() {
		t.Fatalf("after a cleared cache and a scan: %q", choice)
	}

	// no non-images, no local addresses
	if st, _ := upload([]byte("not an image"), "image/png"); st != 400 {
		t.Fatalf("non-image: %d", st)
	}
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngOf(10, 10, color.Black))
	}))
	t.Cleanup(local.Close)
	if st, b := upload([]byte(`{"url": "`+local.URL+`/x.png"}`), "application/json"); st != 502 || !strings.Contains(b, "not public") {
		t.Fatalf("local url: %d %s", st, b)
	}
	if st, _ := upload([]byte(`{"url": "file:///etc/passwd"}`), "application/json"); st != 502 {
		t.Fatalf("file url: %d", st)
	}

	e.json("POST", "/api/admin/users", map[string]any{"username": "anna", "password": "anna-password", "isAdmin": false}, 201, nil)
	e.json("POST", "/api/auth/logout", nil, 200, nil)
	e.json("POST", "/api/auth/login", map[string]string{"username": "anna", "password": "anna-password"}, 200, nil)
	if st, _ := upload(pngOf(10, 10, color.Black), "image/png"); st != 403 {
		t.Fatalf("non-admin: %d", st)
	}
}
