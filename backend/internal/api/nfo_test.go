package api_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// The NFO of a release: CP437 decoded (box drawing, blocks, DOS glyphs), SAUCE dropped, cached
// until the dir changes; a dir without NFO answers [].
func TestReleaseNFO(t *testing.T) {
	e := setup(t)
	e.cfg.CacheDir = t.TempDir()
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	ctx := context.Background()
	folderID := func(name string) int64 {
		var id int64
		if err := e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = $1`, name).Scan(&id); err != nil {
			t.Fatalf("folder %s: %v", name, err)
		}
		return id
	}
	type nfo struct {
		Name string `json:"name"`
		Text string `json:"text"`
	}

	dir := filepath.Join(e.root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")
	// CP437: ╔═╗ █▓ ☺ and a SAUCE record after the end-of-file mark
	write(t, filepath.Join(dir, "00-some_artist-some_title.nfo"), []byte("\xc9\xcd\xbb \xdb\xb2 \x01\r\nLabel......: Label A Records\r\n\x1aSAUCE00junk"))
	write(t, filepath.Join(dir, "extra.NFO"), []byte("utf-8 ✓\n"))
	id := folderID("Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")
	var got []nfo
	e.json("GET", fmt.Sprintf("/api/folders/%d/nfo", id), nil, 200, &got)
	if len(got) != 2 || got[0].Name != "00-some_artist-some_title.nfo" || got[1].Name != "extra.NFO" {
		t.Fatalf("nfo files: %+v", got)
	}
	if want := "╔═╗ █▓ ☺\nLabel......: Label A Records\n"; got[0].Text != want {
		t.Fatalf("cp437: %q, want %q", got[0].Text, want)
	}
	if got[1].Text != "utf-8 ✓\n" {
		t.Fatalf("utf-8: %q", got[1].Text)
	}

	// the cache answers without the share
	os.Remove(filepath.Join(dir, "extra.NFO"))
	e.json("GET", fmt.Sprintf("/api/folders/%d/nfo", id), nil, 200, &got)
	if len(got) != 2 {
		t.Fatalf("cached nfo: %+v", got)
	}

	var none []nfo
	e.json("GET", fmt.Sprintf("/api/folders/%d/nfo", folderID("Merged_Artist-Second_Root-(LA009)-WEB-2023-GRP")), nil, 200, &none)
	if none == nil || len(none) != 0 {
		t.Fatalf("no nfo: %+v", none)
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d/nfo", folderID("Label_A_(LA)")), nil, 404, nil)
}
