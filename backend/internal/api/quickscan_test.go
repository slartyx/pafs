package api_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"plainaudiofs/internal/scanner"
)

// A quick scan does not open releases it already knows: their files are not compared again, the
// dirs below them (CD1, CD2) stay in the index. A full scan still checks everything.
func TestQuickScanSkipsKnownReleases(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	multi := filepath.Join(e.root, "labels", "Label_A_(LA)", "Multi_Artist-Two_Discs-(LA003)-WEB-2024-GRP")
	write(t, filepath.Join(multi, "CD1", "101-multi_artist-one.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(multi, "CD2", "201-multi_artist-two.mp3"), randomBytes(8<<10))
	if err := e.sc.Run(ctx, scanner.Quick); err != nil { // new: read
		t.Fatal(err)
	}
	countBelow := func(rel string) (n int) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM folders WHERE path LIKE $1`, rel+"/%").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := countBelow("Label_A_(LA)/Multi_Artist-Two_Discs-(LA003)-WEB-2024-GRP"); n != 2 {
		t.Fatalf("disc dirs: %d, want 2", n)
	}

	// a file of a known release changes, but the release dir keeps its date: quick does not see it
	rel := filepath.Join(e.root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")
	fi, err := os.Stat(rel)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(rel, "01-some_artist-first.mp3")
	write(t, file, randomBytes(70<<10))
	os.Chtimes(file, time.Now(), time.Now().Add(time.Minute))
	os.Chtimes(rel, fi.ModTime(), fi.ModTime())
	sizeInDB := func() (n int64) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT size FROM tracks WHERE filename = '01-some_artist-first.mp3'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	st := e.sc.Status()
	if st.Skipped < 6 || st.Updated != 0 || st.Removed != 0 || st.Errors != 0 {
		t.Fatalf("quick: %+v, want all known releases skipped, nothing changed", st)
	}
	if n := sizeInDB(); n != 64<<10 {
		t.Fatalf("quick read a known release: size %d", n)
	}
	if n := countBelow("Label_A_(LA)/Multi_Artist-Two_Discs-(LA003)-WEB-2024-GRP"); n != 2 {
		t.Fatalf("disc dirs of a skipped release swept: %d left", n)
	}
	var releases int
	e.pool.QueryRow(ctx, `SELECT count(*) FROM folders WHERE is_release`).Scan(&releases)
	if releases != 7 {
		t.Fatalf("%d releases after the quick scan, want 7", releases)
	}

	// a disc an earlier scan did not finish: its release is opened again although no date changed
	if _, err := e.pool.Exec(ctx, `WITH d AS (UPDATE folders SET files_pending = 3 WHERE name = 'CD2' RETURNING id)
		DELETE FROM tracks WHERE folder_id IN (SELECT id FROM d)`); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{1, 0} {
		if err := e.sc.Run(ctx, scanner.Quick); err != nil {
			t.Fatal(err)
		}
		if st := e.sc.Status(); st.Added != want {
			t.Fatalf("unfinished disc, scan %d: %+v, want %d added", i+1, st, want)
		}
	}

	// a release whose dir changed (files added or removed) is read again
	write(t, filepath.Join(rel, "03-some_artist-third.mp3"), randomBytes(8<<10))
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	if st := e.sc.Status(); st.Added != 1 {
		t.Fatalf("changed release: %+v, want 1 added", st)
	}

	// the full scan checks every file
	if err := e.sc.Run(ctx, scanner.Full); err != nil {
		t.Fatal(err)
	}
	if n := sizeInDB(); n != 70<<10 {
		t.Fatalf("full scan: size %d, want %d", n, 70<<10)
	}
	if st := e.sc.Status(); st.Skipped != 0 {
		t.Fatalf("full scan skipped %d releases", st.Skipped)
	}
}
