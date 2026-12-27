//go:build windows

package api_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"plainaudiofs/internal/scanner"
)

func junction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
}

// A library whose year folders are NTFS junctions (like \\server\music\2001 -> D:\2001):
// Go reports them as irregular files, plain.audio.fs must still walk into them.
func TestJunctionFolders(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	real := filepath.Join(e.root, "q")
	write(t, filepath.Join(real, "2001", "Artist-Album-2001-GRP", "01-a.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(real, "2003", "Other-Thing-WEB-2003-GRP", "01-b.mp3"), randomBytes(8<<10))
	vfs := filepath.Join(e.root, "vfs", "199x-2006")
	os.MkdirAll(vfs, 0o755)
	junction(t, filepath.Join(vfs, "2001"), filepath.Join(real, "2001"))
	junction(t, filepath.Join(vfs, "2003"), filepath.Join(real, "2003"))

	var chk struct {
		OK      bool     `json:"ok"`
		Folders int      `json:"folders"`
		Sample  []string `json:"sample"`
	}
	e.json("POST", "/api/admin/libraries/check", map[string]string{"path": vfs}, 200, &chk)
	if !chk.OK || chk.Folders != 2 {
		t.Fatalf("check: %+v", chk)
	}

	var created struct {
		ID int `json:"id"`
	}
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "199x-2006", "roots": []string{vfs}}, 201, &created)
	if err := e.sc.Run(ctx, scanner.Full, created.ID); err != nil {
		t.Fatal(err)
	}
	count := func() (n int) {
		e.pool.QueryRow(ctx, `SELECT count(*) FROM folders WHERE library_id = $1 AND is_release`, created.ID).Scan(&n)
		return
	}
	if n := count(); n != 2 {
		t.Fatalf("releases behind junctions: %d, want 2", n)
	}

	// the target of one junction disappears (drive not mounted): its releases must not be swept
	os.RemoveAll(filepath.Join(real, "2003"))
	if err := e.sc.Run(ctx, scanner.Quick, created.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Fatalf("after a broken junction: %d releases, want 2 (nothing swept)", n)
	}
}
