package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Downloads: only for users the admin allowed, tracks 1:1, releases as zip without site files,
// and a ban after too many.
func TestDownloads(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	var anna struct {
		ID int64 `json:"id"`
	}
	e.json("POST", "/api/admin/users", map[string]any{"username": "anna", "password": "anna-password", "isAdmin": false}, 201, &anna)
	jar, _ := cookiejar.New(nil)
	a := &env{t: t, pool: e.pool, sc: e.sc, srv: e.srv, client: &http.Client{Jar: jar}, root: e.root}
	a.json("POST", "/api/auth/login", map[string]string{"username": "anna", "password": "anna-password"}, 200, nil)
	ctx := context.Background()

	dir := filepath.Join(e.root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")
	write(t, filepath.Join(dir, "00-some_artist-some_title.sfv"), []byte("01-some_artist-first.mp3 01234567\n"))
	write(t, filepath.Join(dir, "folder.jpg"), []byte("picture"))
	write(t, filepath.Join(dir, "Covers", "back.jpg"), []byte("picture"))
	write(t, filepath.Join(dir, "00-some_artist-some_title.m3u"), []byte("01-some_artist-first.mp3\n"))
	write(t, filepath.Join(dir, ".message"), []byte("site file"))
	write(t, filepath.Join(dir, ".ioFTPD"), []byte("site file"))
	write(t, filepath.Join(dir, "[ZS] - ( 2F - 0.1MB - COMPLETE ) - [ZS]", "x.jpg"), []byte("hidden dir"))
	var rel, trackID int64
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Some_Artist-Some_Title-(LA001)-WEB-2024-GRP'`).Scan(&rel)
	e.pool.QueryRow(ctx, `SELECT id FROM tracks WHERE filename = '01-some_artist-first.mp3'`).Scan(&trackID)
	get := func(c *env, p string) (int, []byte, http.Header) {
		resp := c.do("GET", p, nil, nil)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b, resp.Header
	}
	trackURL := fmt.Sprintf("/api/tracks/%d/download", trackID)
	zipURL := fmt.Sprintf("/api/folders/%d/download", rel)

	// not allowed until the admin says so
	if st, _, _ := get(a, trackURL); st != 403 {
		t.Fatalf("download without permission: %d", st)
	}
	if st, _, _ := get(a, "/api/downloads/check?kind=release"); st != 403 {
		t.Fatalf("check without permission: %d", st)
	}
	e.json("PATCH", fmt.Sprintf("/api/admin/users/%d", anna.ID), map[string]any{"canDownload": true}, 200, nil)

	// the track as it is on disk
	st, b, h := get(a, trackURL)
	want, _ := os.ReadFile(filepath.Join(dir, "01-some_artist-first.mp3"))
	if st != 200 || !bytes.Equal(b, want) || !strings.Contains(h.Get("Content-Disposition"), `filename=01-some_artist-first.mp3`) {
		t.Fatalf("track download: %d, %d bytes, %q", st, len(b), h.Get("Content-Disposition"))
	}

	// the release: audio, sfv, nfo, pictures; no site files, no [ZS] dir
	st, b, h = get(a, zipURL)
	if st != 200 || h.Get("Content-Type") != "application/zip" {
		t.Fatalf("release download: %d %v", st, h)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	var files []*zip.File
	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Method != zip.Store {
			t.Errorf("%s: compressed", f.Name)
		}
		if !f.FileInfo().IsDir() {
			files = append(files, f)
		}
	}
	const top = "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP/"
	wantNames := []string{top, top + "00-some_artist-some_title.m3u", top + "00-some_artist-some_title.nfo", top + "00-some_artist-some_title.sfv",
		top + "01-some_artist-first.mp3", top + "02-some_artist-second.mp3", top + "folder.jpg", top + "Covers/", top + "Covers/back.jpg"}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("zip: %v, want %v", names, wantNames)
	}
	if !zr.File[0].FileInfo().IsDir() || !zr.File[7].FileInfo().IsDir() {
		t.Fatalf("zip: the dirs are no dir entries")
	}
	rc, _ := files[3].Open()
	got, _ := io.ReadAll(rc)
	if !bytes.Equal(got, want) {
		t.Fatalf("zip: mp3 differs")
	}
	var label int64
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Label_A_(LA)'`).Scan(&label)
	if st, _, _ := get(a, fmt.Sprintf("/api/folders/%d/download", label)); st != 404 {
		t.Fatalf("download of a label folder: %d", st)
	}

	// too many tracks in an hour: banned, also for releases; the admin lifts the ban
	e.cfg.DownloadMaxTracks = 2
	e.cfg.DownloadBan = 3600e9
	if st, _, _ := get(a, trackURL); st != 200 {
		t.Fatalf("second track: %d", st)
	}
	if st, b, _ := get(a, "/api/downloads/check?kind=track"); st != 429 || !strings.Contains(string(b), "limit reached") {
		t.Fatalf("check at the limit: %d %s", st, b)
	}
	if st, _, _ := get(a, "/api/downloads/check?kind=release"); st != 204 {
		t.Fatalf("check for a release at the track limit: %d", st)
	}
	if st, b, _ := get(a, trackURL); st != 429 || !strings.Contains(string(b), "too many downloads") {
		t.Fatalf("third track: %d %s", st, b)
	}
	if st, _, _ := get(a, zipURL); st != 403 {
		t.Fatalf("release while banned: %d", st)
	}
	resume := func(rg string) int {
		resp := a.do("GET", trackURL, nil, map[string]string{"Range": rg})
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if st := resume("bytes=1-"); st != 403 {
		t.Fatalf("range while banned: %d", st)
	}
	// admins are not limited
	if st, _, _ := get(e, trackURL); st != 200 {
		t.Fatalf("admin track: %d", st)
	}
	e.json("PATCH", fmt.Sprintf("/api/admin/users/%d", anna.ID), map[string]any{"liftDownloadBan": true}, 200, nil)
	if st, _, _ := get(a, zipURL); st != 200 {
		t.Fatalf("release after the ban was lifted: %d", st)
	}
	var n int
	e.pool.QueryRow(ctx, `SELECT count(*) FROM downloads WHERE user_id = $1 AND bytes > 0`, anna.ID).Scan(&n)
	if n != 4 {
		t.Fatalf("logged downloads with bytes: %d", n)
	}

	// a resumed download is no other track, but its bytes count
	bytesOf := func() (n, sum int64) {
		e.pool.QueryRow(ctx, `SELECT count(*), sum(bytes) FROM downloads WHERE user_id = $1`, anna.ID).Scan(&n, &sum)
		return
	}
	n0, sum0 := bytesOf()
	if st := resume("bytes=100-"); st != 206 {
		t.Fatalf("resumed: %d", st)
	}
	// the server logs after the answer is out
	n1, sum1 := bytesOf()
	for i := 0; i < 50 && sum1 == sum0; i++ {
		time.Sleep(20 * time.Millisecond)
		n1, sum1 = bytesOf()
	}
	if n1 != n0 || sum1-sum0 != int64(len(want))-100 {
		t.Fatalf("resumed: %d more downloads, %d bytes, want %d", n1-n0, sum1-sum0, len(want)-100)
	}
	// past the GB limit; without a ban time it is refused, but no ban starts
	e.cfg.DownloadMaxGB, e.cfg.DownloadBan = 1, 0
	e.pool.Exec(ctx, `UPDATE downloads SET bytes = 1 << 30 WHERE id = (SELECT max(id) FROM downloads WHERE user_id = $1)`, anna.ID)
	if st := resume("bytes=100-"); st != 429 {
		t.Fatalf("resumed past the GB limit: %d", st)
	}
	if st, b, _ := get(a, zipURL); st != 429 || !strings.Contains(string(b), "try again later") {
		t.Fatalf("release past the GB limit: %d %s", st, b)
	}
	// without an earlier download a range is a download like any other
	e.pool.Exec(ctx, `DELETE FROM downloads WHERE user_id = $1`, anna.ID)
	e.cfg.DownloadMaxTracks = 1
	if st := resume("bytes=100-"); st != 206 {
		t.Fatalf("range without a download: %d", st)
	}
	if n, _ := bytesOf(); n != 1 {
		t.Fatalf("range without a download: %d logged", n)
	}
}
