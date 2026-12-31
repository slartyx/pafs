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
// dirs below them (CD1, CD2) stay in the index. A complete scan still checks everything.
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

	// old releases: quick does not even look at their date, full does
	old := time.Now().AddDate(0, -3, 0).Truncate(time.Second)
	os.Chtimes(rel, old, old)
	if err := e.sc.Run(ctx, scanner.Quick); err != nil { // the date changed: stored
		t.Fatal(err)
	}
	write(t, filepath.Join(rel, "04-some_artist-fourth.mp3"), randomBytes(8<<10))
	for _, c := range []struct {
		mode  scanner.Mode
		added int64
	}{{scanner.Quick, 0}, {scanner.Full, 1}} {
		if err := e.sc.Run(ctx, c.mode); err != nil {
			t.Fatal(err)
		}
		if st := e.sc.Status(); st.Added != c.added || st.Skipped < 5 || st.Removed != 0 || st.DirsRemoved != 0 {
			t.Fatalf("old release, %s: %+v, want %d added", c.mode, st, c.added)
		}
	}
	// a file added to a disc dir: the date of the release stays the same
	mfi, _ := os.Stat(multi)
	write(t, filepath.Join(multi, "CD2", "202-multi_artist-three.mp3"), randomBytes(8<<10))
	os.Chtimes(multi, mfi.ModTime(), mfi.ModTime())
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	if st := e.sc.Status(); st.Added != 1 {
		t.Fatalf("changed disc: %+v, want 1 added", st)
	}

	// only the complete scan checks every file
	fi, _ = os.Stat(rel)
	write(t, file, randomBytes(71<<10))
	os.Chtimes(rel, fi.ModTime(), fi.ModTime())
	if err := e.sc.Run(ctx, scanner.Full); err != nil {
		t.Fatal(err)
	}
	if n := sizeInDB(); n != 70<<10 {
		t.Fatalf("full scan: size %d, want %d", n, 70<<10)
	}
	if err := e.sc.Run(ctx, scanner.Complete); err != nil {
		t.Fatal(err)
	}
	if n := sizeInDB(); n != 71<<10 {
		t.Fatalf("complete scan: size %d, want %d", n, 71<<10)
	}
	if st := e.sc.Status(); st.Skipped != 0 {
		t.Fatalf("complete scan skipped %d releases", st.Skipped)
	}
}

// A dir of a merged library that moves to another root keeps its tracks and what belongs to them.
func TestMovedToOtherRoot(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	const name = "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP"
	from := filepath.Join(e.root, "labels", "Label_A_(LA)", name)
	to := filepath.Join(e.root, "labels_b", "Label_A_(LA)", name)
	// back and forth like on another disk: the date of the dir stays the same
	move := func(from, to string) {
		t.Helper()
		fi, err := os.Stat(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(to, fi.ModTime(), fi.ModTime())
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	type row struct {
		n, roots, minID, maxID, favs, plays, listed, vectors, failures int64
		root                                                           int16
		cover                                                          string
	}
	state := func() (r row) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT t.root_idx), min(t.id), max(t.id), min(t.root_idx), coalesce(min(f.cover), ''),
			(SELECT count(*) FROM fav_tracks), (SELECT count(*) FROM plays), (SELECT count(*) FROM playlist_tracks),
			(SELECT count(*) FROM emb_clap), (SELECT count(*) FROM emb_failures)
			FROM tracks t JOIN folders f ON f.id = t.folder_id WHERE f.name = $1`, name).
			Scan(&r.n, &r.roots, &r.minID, &r.maxID, &r.root, &r.cover, &r.favs, &r.plays, &r.listed, &r.vectors, &r.failures); err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := state()
	exec(`INSERT INTO fav_tracks (user_id, track_id) SELECT u.id, $1 FROM users u`, first.minID)
	exec(`INSERT INTO plays (user_id, track_id) SELECT u.id, $1 FROM users u`, first.minID)
	exec(`WITH p AS (INSERT INTO playlists (user_id, name) SELECT id, 'mine' FROM users RETURNING id)
		INSERT INTO playlist_tracks (playlist_id, position, track_id) SELECT id, 1, $1 FROM p`, first.minID)
	exec(`INSERT INTO emb_clap (track_id, file_size, file_mtime, model, v)
		SELECT id, size, mtime, 'm', array_fill(0.1::real, ARRAY[512])::vector FROM tracks WHERE id = $1`, first.minID)
	exec(`INSERT INTO emb_failures (track_id, model, file_size, file_mtime, message)
		SELECT id, 'clap', size, mtime, 'path not found' FROM tracks WHERE id = $1`, first.maxID)
	exec(`UPDATE folders SET cover = 'file:0/a.jpg' WHERE name = $1`, name)

	check := func(what string, root int16, sameIDs bool, cover string) {
		t.Helper()
		st, got := e.sc.Status(), state()
		if got.n != 2 || got.roots != 1 || got.root != root || got.favs != 1 || got.plays != 1 || got.listed != 1 || got.vectors != 1 || got.cover != cover {
			t.Fatalf("%s: %+v, scan %+v", what, got, st)
		}
		if same := got.minID == first.minID && got.maxID == first.maxID; same != sameIDs {
			t.Fatalf("%s: ids %d..%d, first %d..%d", what, got.minID, got.maxID, first.minID, first.maxID)
		}
		var dirs int
		e.pool.QueryRow(ctx, `SELECT count(*) FROM folders WHERE name = $1 AND is_release AND rel_tracks = 2`, name).Scan(&dirs)
		if dirs != 1 || st.Errors != 0 || st.DirsRemoved != 0 {
			t.Fatalf("%s: %d dirs, scan %+v", what, dirs, st)
		}
	}

	// also when the release is old: its place is not the one in the index
	old := time.Now().AddDate(0, -3, 0).Truncate(time.Second)
	os.Chtimes(from, old, old)
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE folders SET cover = 'file:0/a.jpg' WHERE name = $1`, name)
	move(from, to)
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	check("moved", 1, true, "file:1/a.jpg")
	if st := e.sc.Status(); st.Added != 0 || st.Updated != 2 || st.Removed != 0 {
		t.Fatalf("moved: %+v, want 2 updated", st)
	}
	if n := state().failures; n != 0 {
		t.Fatalf("moved: %d failures of the analysis left", n)
	}

	// what an earlier version left behind: the old tracks next to the ones of the new place
	exec(`UPDATE tracks t SET root_idx = 0 FROM folders f WHERE f.id = t.folder_id AND f.name = $1`, name)
	exec(`UPDATE folders SET cover = 'file:0/a.jpg' WHERE name = $1`, name)
	exec(`INSERT INTO tracks (folder_id, root_idx, filename, file_sort, size, mtime, format, title, sort_key, search_text)
		SELECT folder_id, 1, filename, file_sort, size, mtime, format, title, sort_key, search_text
		FROM tracks WHERE id = ANY($1)`, []int64{first.minID, first.maxID})
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	if st := e.sc.Status(); st.Added != 0 || st.Removed != 2 || st.Skipped < 6 {
		t.Fatalf("doubled: %+v, want 2 removed", st)
	}
	check("doubled", 1, false, "file:1/a.jpg")

	// the same release in both roots is no move: both stay, in every mode
	copyDir := func(from, to string) {
		t.Helper()
		if err := os.CopyFS(to, os.DirFS(from)); err != nil {
			t.Fatal(err)
		}
	}
	copyDir(to, from)
	for _, m := range []scanner.Mode{scanner.Complete, scanner.Quick, scanner.Full, scanner.Quick} {
		if err := e.sc.Run(ctx, m); err != nil {
			t.Fatal(err)
		}
		if got := state(); got.n != 4 || got.roots != 2 || got.favs != 1 {
			t.Fatalf("in both roots, %s: %+v", m, got)
		}
	}
	// a root that cannot be read: nothing is removed
	if err := os.Rename(filepath.Join(e.root, "labels_b"), filepath.Join(e.root, "away")); err != nil {
		t.Fatal(err)
	}
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	if got := state(); got.n != 4 {
		t.Fatalf("root away: %+v", got)
	}
}
