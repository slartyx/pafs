package api_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"testing"

	"plainaudiofs/internal/transcode"
)

func TestStreamTranscode(t *testing.T) {
	e := setup(t)
	ff := transcode.Detect("ffmpeg")
	if ff == nil {
		t.Skip("no ffmpeg with libopus and libmp3lame")
	}
	ctx := context.Background()
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	// make one indexed track real audio (the test library holds random bytes)
	var id int64
	var root, dir, name string
	if err := e.pool.QueryRow(ctx, `
		SELECT t.id, coalesce(lb.roots[t.root_idx + 1], lb.root), f.path, t.filename
		FROM tracks t JOIN folders f ON f.id = t.folder_id JOIN libraries lb ON lb.id = f.library_id
		WHERE t.filename LIKE '%.mp3' ORDER BY t.id LIMIT 1`).Scan(&id, &root, &dir, &name); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, filepath.FromSlash(dir), name)
	if out, err := exec.Command(ff.Path, "-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=duration=6", file).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE tracks SET duration_ms = 6000 WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	get := func(method, q string, want int) ([]byte, map[string]string) {
		t.Helper()
		resp := e.do(method, fmt.Sprintf("/api/stream/%d%s", id, q), nil, nil)
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, q, resp.StatusCode, want, body)
		}
		h := map[string]string{}
		for _, k := range []string{"Content-Type", "Accept-Ranges", "X-Content-Duration", "X-Pafs-Offset", "Content-Length"} {
			h[k] = resp.Header.Get(k)
		}
		return body, h
	}

	whole, h := get("GET", "?quality=opus64", 200)
	if !bytes.HasPrefix(whole, []byte{0x1a, 0x45, 0xdf, 0xa3}) || h["Content-Type"] != "audio/webm; codecs=opus" ||
		h["Accept-Ranges"] != "none" || h["X-Content-Duration"] != "6.000" || h["Content-Length"] != "" {
		t.Fatalf("opus: %d bytes, %v", len(whole), h)
	}
	part, h := get("GET", "?quality=opus64&t=4.5", 200)
	if h["X-Content-Duration"] != "1.500" || h["X-Pafs-Offset"] != "4.500" || len(part) == 0 || len(part) >= len(whole)/2 {
		t.Fatalf("seek: %d of %d bytes, %v", len(part), len(whole), h)
	}
	mp3, h := get("GET", "?quality=mp3192", 200)
	if h["Content-Type"] != "audio/mpeg" || len(mp3) < 1000 {
		t.Fatalf("mp3: %d bytes, %v", len(mp3), h)
	}
	if body, _ := get("HEAD", "?quality=opus64", 200); len(body) != 0 {
		t.Fatal("HEAD with a body")
	}
	get("GET", "?quality=flac", 400)
	get("GET", "?quality=opus64&t=-1", 400)
	get("GET", "?quality=opus64&t=NaN", 400)
	// the original with byte ranges as before
	if _, h := get("GET", "?quality=original", 200); h["Accept-Ranges"] != "bytes" {
		t.Fatalf("original: %v", h)
	}
}
