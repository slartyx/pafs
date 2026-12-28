package api_test

import (
	"context"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plainaudiofs/internal/auth"
)

// A cast device has no cookie: it streams with a signed ?st= token for exactly one track.
func TestStreamToken(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var trackID, other, userID int64
	if err := e.pool.QueryRow(ctx, `SELECT min(id), max(id) FROM tracks WHERE format = 1`).Scan(&trackID, &other); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'tester'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewStore(e.pool, time.Hour).StreamSigner(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tok := signer.Sign(trackID, auth.TokenOwner{UserID: userID}, time.Now().Add(time.Hour))
	get := func(path string, hdr map[string]string) *http.Response {
		t.Helper()
		resp := e.do("GET", path, nil, hdr) // e.client has no session cookie: not logged in
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}

	if r := get(fmt.Sprintf("/api/stream/%d", trackID), nil); r.StatusCode != 401 {
		t.Fatalf("no cookie, no token: %d", r.StatusCode)
	}
	r := get(fmt.Sprintf("/api/stream/%d?st=%s&q=abc", trackID, tok), nil)
	if r.StatusCode != 200 || r.Header.Get("Access-Control-Allow-Origin") != "*" || r.Header.Get("Content-Type") != "audio/mpeg" ||
		r.Header.Get("transferMode.dlna.org") != "Streaming" || !strings.Contains(r.Header.Get("contentFeatures.dlna.org"), "DLNA.ORG_OP=01") {
		t.Fatalf("token: %d %v", r.StatusCode, r.Header)
	}
	if r := get(fmt.Sprintf("/api/stream/%d?st=%s", trackID, tok), map[string]string{"Range": "bytes=100-199"}); r.StatusCode != 206 {
		t.Fatalf("range with token: %d", r.StatusCode)
	}
	if r := get(fmt.Sprintf("/api/stream/%d?st=%s", other, tok), nil); r.StatusCode != 401 {
		t.Fatalf("token for another track: %d", r.StatusCode)
	}
	if r := get(fmt.Sprintf("/api/stream/%d?st=%s", trackID, tok[:len(tok)-2]+"AA"), nil); r.StatusCode != 401 {
		t.Fatalf("tampered token: %d", r.StatusCode)
	}
	if r := get(fmt.Sprintf("/api/stream/%d?st=%s", trackID, signer.Sign(trackID, auth.TokenOwner{UserID: userID}, time.Now().Add(-time.Second))), nil); r.StatusCode != 401 {
		t.Fatalf("expired token: %d", r.StatusCode)
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
		t.Fatal(err)
	}
	if r := get(fmt.Sprintf("/api/stream/%d?st=%s", trackID, tok), nil); r.StatusCode != 401 {
		t.Fatalf("token of a deleted user: %d", r.StatusCode)
	}
}

// The display of a cast device fetches the cover of the release with a signed token of its own.
func TestCoverToken(t *testing.T) {
	e := setup(t)
	e.cfg.CacheDir = t.TempDir()
	ctx := context.Background()
	var rel, other, userID int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = 'Some_Artist-Some_Title-(LA001)-WEB-2024-GRP'`).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE is_release AND id <> $1 LIMIT 1`, rel).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'tester'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(e.root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP", "00-front.png"), pngOf(800, 800, color.White))
	signer, err := auth.NewStore(e.pool, time.Hour).StreamSigner(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tok := signer.SignCover(rel, auth.TokenOwner{UserID: userID}, time.Now().Add(time.Hour))
	get := func(path string) *http.Response {
		t.Helper()
		resp := e.do("GET", path, nil, nil) // not logged in
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}

	if r := get(fmt.Sprintf("/api/folders/%d/cover", rel)); r.StatusCode != 401 {
		t.Fatalf("no cookie, no token: %d", r.StatusCode)
	}
	if r := get(fmt.Sprintf("/api/folders/%d/cover?st=%s", rel, tok)); r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/jpeg" ||
		r.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("cover token: %d %v", r.StatusCode, r.Header)
	}
	if r := get(fmt.Sprintf("/api/folders/%d/cover?st=%s", other, tok)); r.StatusCode != 401 {
		t.Fatalf("cover token for another release: %d", r.StatusCode)
	}
	// a stream token for a track with the same number does not open the cover, and the other way round
	if r := get(fmt.Sprintf("/api/folders/%d/cover?st=%s", rel, signer.Sign(rel, auth.TokenOwner{UserID: userID}, time.Now().Add(time.Hour)))); r.StatusCode != 401 {
		t.Fatalf("stream token on a cover: %d", r.StatusCode)
	}
	if r := get(fmt.Sprintf("/api/stream/%d?st=%s", rel, tok)); r.StatusCode != 401 {
		t.Fatalf("cover token on a stream: %d", r.StatusCode)
	}
}
