package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"

	"plainaudiofs/internal/scanner"
)

type adminLib struct {
	ID        int      `json:"id"`
	Name      string   `json:"name"`
	Roots     []string `json:"roots"`
	LabelDirs bool     `json:"labelDirs"`
	Releases  int64    `json:"releases"`
	Tracks    int64    `json:"tracks"`
}

// A running scan can be stopped while it reads the shares; what it read stays, nothing is deleted.
func TestScanCancel(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	e.json("POST", "/api/scan/cancel", map[string]any{}, 409, nil) // nothing running

	for i := range 20 {
		write(t, filepath.Join(e.root, "mp3", "2024", "2024-12", "Slow-Release-WEB-2024-X", fmt.Sprintf("%02d-slow.mp3", i)), randomBytes(8<<10))
	}
	var before int64
	e.pool.QueryRow(ctx, `SELECT count(*) FROM tracks`).Scan(&before)

	// a slow scanner (2 tag reads per second), as the server's would be
	slow := *e.cfg
	slow.MaxFilesPerSec = 2
	srv := httptest.NewServer(api.New(&slow, e.pool, auth.NewStore(e.pool, time.Hour), scanner.New(&slow, e.pool), nil).Handler())
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	adm := &env{t: t, pool: e.pool, srv: srv, client: &http.Client{Jar: jar}}
	adm.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	adm.json("POST", "/api/scan", map[string]any{"mode": "quick"}, 202, nil)
	time.Sleep(1500 * time.Millisecond)
	adm.json("POST", "/api/scan/cancel", map[string]any{}, 202, nil)

	var st struct {
		Current struct {
			Running bool `json:"running"`
		} `json:"current"`
		Runs []struct {
			Status  string  `json:"status"`
			Message *string `json:"message"`
			Errors  int64   `json:"errors"`
		} `json:"runs"`
		Problems []any `json:"problems"`
	}
	for i := 0; ; i++ {
		adm.json("GET", "/api/scan/status", nil, 200, &st)
		if !st.Current.Running && st.Runs[0].Status != "running" {
			break
		}
		if i > 50 {
			t.Fatal("scan did not stop")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if r := st.Runs[0]; r.Status != "cancelled" || (r.Message != nil && *r.Message != "") || r.Errors != 0 || len(st.Problems) != 0 {
		t.Fatalf("after cancel: %+v, %d problems (want status cancelled, no message, no errors)", r, len(st.Problems))
	}
	var after int64
	e.pool.QueryRow(ctx, `SELECT count(*) FROM tracks`).Scan(&after)
	if after < before || after >= before+20 {
		t.Fatalf("tracks before %d, after %d: want some but not all of the 20 new ones", before, after)
	}
	// the totals follow although the scan did not finish
	var counted int64
	e.pool.QueryRow(ctx, `SELECT sum(tracks) FROM library_stats`).Scan(&counted)
	if counted != after {
		t.Fatalf("library_stats after a stopped scan: %d tracks, want %d", counted, after)
	}

	// the date of the dir is stored, but the next quick scan still reads what the stopped one left out
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	e.pool.QueryRow(ctx, `SELECT count(*) FROM tracks`).Scan(&after)
	if after != before+20 {
		t.Fatalf("quick scan after a stopped one: %d tracks, want %d", after, before+20)
	}
	var pending int
	e.pool.QueryRow(ctx, `SELECT count(*) FROM folders WHERE files_pending > 0`).Scan(&pending)
	if pending != 0 {
		t.Fatalf("%d dirs still pending after a complete scan", pending)
	}
}

// While something else holds the scan lock (the ai analysis, "pafs scan"), a scan does not start and says so.
func TestScanLockHeld(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(7231002)`); err != nil {
		t.Fatal(err)
	}
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	e.json("POST", "/api/scan", map[string]any{"mode": "full"}, 409, nil)
	if err := e.sc.Start(ctx, scanner.Quick); !errors.Is(err, scanner.ErrRunning) {
		t.Fatalf("start with the lock held: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock(7231002)`); err != nil {
		t.Fatal(err)
	}
	if err := e.sc.Run(ctx, scanner.Full); err != nil {
		t.Fatal(err)
	}
	scan, full, err := e.sc.LastStarted(ctx)
	if err != nil || time.Since(full) > time.Minute || scan.Before(full) {
		t.Fatalf("last started: %v %v %v", scan, full, err)
	}
}

// A scan of one library leaves the others alone: no new files picked up, nothing swept.
func TestScanOneLibrary(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	var libs []adminLib
	e.json("GET", "/api/admin/libraries", nil, 200, &libs)
	ids := map[string]int{}
	for _, l := range libs {
		ids[l.Name] = l.ID
	}
	count := func(lib string) (n int64) {
		e.pool.QueryRow(context.Background(), `SELECT count(*) FROM tracks t JOIN folders f ON f.id = t.folder_id
			JOIN libraries l ON l.id = f.library_id WHERE l.name = $1`, lib).Scan(&n)
		return
	}
	labels, months := count("Labels"), count("Months")

	// a new release in each library, and one release removed from Labels
	write(t, filepath.Join(e.root, "mp3", "2024", "2024-11", "New-Month-WEB-2024-X", "01-new.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(e.root, "labels", "Label_A_(LA)", "New_Label-Release-(LA002)-WEB-2024-X", "01-new.mp3"), randomBytes(8<<10))
	os.RemoveAll(filepath.Join(e.root, "labels", "Fabric_(FABRIC)"))

	e.json("POST", "/api/scan", map[string]any{"mode": "quick", "libraryId": 99999}, 404, nil)
	e.json("POST", "/api/scan", map[string]any{"mode": "quick", "libraryId": ids["Months"]}, 202, nil)
	var st struct {
		Current struct {
			Running bool `json:"running"`
		} `json:"current"`
		Runs []struct {
			Status    string  `json:"status"`
			Libraries *string `json:"libraries"`
		} `json:"runs"`
	}
	for i := 0; ; i++ {
		e.json("GET", "/api/scan/status", nil, 200, &st)
		if !st.Current.Running && len(st.Runs) > 0 && st.Runs[0].Status != "running" {
			break
		}
		if i > 100 {
			t.Fatal("scan did not finish")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if st.Runs[0].Status != "done" || st.Runs[0].Libraries == nil || *st.Runs[0].Libraries != "Months" {
		t.Fatalf("run: %+v", st.Runs[0])
	}
	if got := count("Months"); got != months+1 {
		t.Fatalf("Monate: %d tracks, want %d", got, months+1)
	}
	if got := count("Labels"); got != labels {
		t.Fatalf("Labels changed by a Monate scan: %d tracks, want %d", got, labels)
	}

	// now Labels alone: the new release comes in, the removed label folder goes
	if err := e.sc.Run(context.Background(), scanner.Quick, ids["Labels"]); err != nil {
		t.Fatal(err)
	}
	if got := count("Labels"); got != labels+1-1 {
		t.Fatalf("Labels after its own scan: %d tracks, want %d", got, labels)
	}
	var fabric int
	e.pool.QueryRow(context.Background(), `SELECT count(*) FROM folders WHERE name = 'Fabric_(FABRIC)'`).Scan(&fabric)
	if fabric != 0 {
		t.Fatal("removed label folder still indexed")
	}
}

// art/<Artist>/<Release>/: the artist folder is the artist; _CLOSED and zipscript dirs are no folders.
func TestArtistLibrary(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	art := filepath.Join(e.root, "art")
	doors := filepath.Join(art, "The_Doors")
	write(t, filepath.Join(doors, "The_Doors-Live_In_Boston_1970-3CD-2007-GRP", "CD1", "101-the_doors-intro.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(doors, "The_Doors-Live_In_Boston_1970-3CD-2007-GRP", "CD2", "201-the_doors-outro.mp3"), randomBytes(8<<10))
	strange := filepath.Join(doors, "The_Doors-Strange_Days-(Deluxe_Edition)-2007-GRP")
	write(t, filepath.Join(strange, "01-the_doors-strange_days.mp3"), randomBytes(8<<10))
	os.MkdirAll(filepath.Join(strange, "-[100%]-[95.04MB in 15 files with 15 tracks - Psychedelic Rock 2007 201kbps]-[race won by x]-"), 0o755)
	write(t, filepath.Join(doors, "Ray_Manzarek_and_The_Doors-Odd_Title-WEB-2010-GRP", "01-x.mp3"), randomBytes(8<<10))
	os.MkdirAll(filepath.Join(doors, "_CLOSED_"), 0o755)
	write(t, filepath.Join(art, "The_Clash_CLOSED", "The_Clash-London_Calling-1979-GRP", "01-london.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(art, "_artist_suggestions", "Someone-Something-2020-X", "01.mp3"), randomBytes(8<<10))

	var created struct {
		ID int `json:"id"`
	}
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "Artists", "roots": []string{art}, "labelDirs": true, "artistDirs": true}, 400, nil)
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "Artists", "roots": []string{art}, "artistDirs": true}, 201, &created)
	if err := e.sc.Run(context.Background(), scanner.Full, created.ID); err != nil {
		t.Fatal(err)
	}
	type rel struct {
		name, artist, relArtist, genre string
	}
	releases := func() map[string]rel {
		rows, _ := e.pool.Query(context.Background(), `SELECT f.name, coalesce(a.name, ''), coalesce(f.rel_artist, ''), coalesce(f.genre, '')
			FROM folders f LEFT JOIN artists a ON a.id = f.artist_id WHERE f.library_id = $1 AND f.is_release`, created.ID)
		m := map[string]rel{}
		for rows.Next() {
			var r rel
			rows.Scan(&r.name, &r.artist, &r.relArtist, &r.genre)
			m[r.name] = r
		}
		return m
	}
	got := releases()
	want := map[string]string{
		"The_Doors-Live_In_Boston_1970-3CD-2007-GRP":        "The Doors",
		"The_Doors-Strange_Days-(Deluxe_Edition)-2007-GRP":  "The Doors",
		"Ray_Manzarek_and_The_Doors-Odd_Title-WEB-2010-GRP": "The Doors", // grouped under the folder
		"The_Clash-London_Calling-1979-GRP":                 "The Clash", // _CLOSED is no part of the name
	}
	if len(got) != len(want) {
		t.Fatalf("releases: %+v", got)
	}
	for name, artist := range want {
		if got[name].artist != artist {
			t.Errorf("%s: artist %q, want %q", name, got[name].artist, artist)
		}
	}
	if r := got["Ray_Manzarek_and_The_Doors-Odd_Title-WEB-2010-GRP"]; r.relArtist != "Ray Manzarek and The Doors" {
		t.Errorf("shown artist: %q", r.relArtist)
	}
	if g := got["The_Doors-Strange_Days-(Deluxe_Edition)-2007-GRP"].genre; g != "Psychedelic Rock" {
		t.Errorf("genre from the zipscript dir: %q", g)
	}
	var markers int
	e.pool.QueryRow(context.Background(), `SELECT count(*) FROM folders WHERE library_id = $1 AND (name LIKE '-[%' OR name = '_CLOSED_' OR name = '_artist_suggestions')`, created.ID).Scan(&markers)
	if markers != 0 {
		t.Errorf("%d marker/_ folders indexed", markers)
	}

	// artist folders off: the artists follow the release names, without a scan
	e.json("PATCH", fmt.Sprintf("/api/admin/libraries/%d", created.ID), map[string]any{"artistDirs": false}, 200, nil)
	if a := releases()["Ray_Manzarek_and_The_Doors-Odd_Title-WEB-2010-GRP"].artist; a != "Ray Manzarek and The Doors" {
		t.Errorf("after switching artist folders off: %q", a)
	}
	e.json("PATCH", fmt.Sprintf("/api/admin/libraries/%d", created.ID), map[string]any{"artistDirs": true}, 200, nil)
	if a := releases()["Ray_Manzarek_and_The_Doors-Odd_Title-WEB-2010-GRP"].artist; a != "The Doors" {
		t.Errorf("after switching artist folders on again: %q", a)
	}
}

func TestLibraryAdmin(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	list := func() map[string]adminLib {
		var libs []adminLib
		e.json("GET", "/api/admin/libraries", nil, 200, &libs)
		m := map[string]adminLib{}
		for _, l := range libs {
			m[l.Name] = l
		}
		return m
	}
	libs := list()
	labels := libs["Labels"]
	if len(libs) != 2 || len(labels.Roots) != 2 || !labels.LabelDirs || labels.Tracks == 0 {
		t.Fatalf("libraries: %+v", libs)
	}

	// path check
	var chk struct {
		OK      bool     `json:"ok"`
		Error   string   `json:"error"`
		Folders int      `json:"folders"`
		Sample  []string `json:"sample"`
	}
	e.json("POST", "/api/admin/libraries/check", map[string]string{"path": filepath.Join(e.root, "mp3")}, 200, &chk)
	if !chk.OK || chk.Folders != 1 || chk.Sample[0] != "2024" {
		t.Fatalf("check mp3: %+v", chk)
	}
	e.json("POST", "/api/admin/libraries/check", map[string]string{"path": filepath.Join(e.root, "missing")}, 200, &chk)
	if chk.OK || chk.Error == "" {
		t.Fatalf("check missing: %+v", chk)
	}

	// create: validation, duplicate names, then a scan fills it
	month := filepath.Join(e.root, "mp3", "2024")
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "New", "roots": []string{filepath.Join(e.root, "missing")}}, 400, nil)
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "New", "roots": []string{}}, 400, nil)
	e.json("POST", "/api/admin/libraries", map[string]any{"name": " ", "roots": []string{month}}, 400, nil)
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "New", "roots": []string{month, month + string(filepath.Separator)}}, 400, nil)
	var created struct {
		ID int `json:"id"`
	}
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "New", "roots": []string{month}}, 201, &created)
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "new", "roots": []string{month}}, 409, nil)
	if err := e.sc.Run(context.Background(), scanner.Quick); err != nil {
		t.Fatal(err)
	}
	if n := list()["New"]; n.ID != created.ID || n.Releases != 3 {
		t.Fatalf("new library after scan: %+v", n)
	}

	// rename (root folder follows) and reorder
	e.json("PATCH", fmt.Sprintf("/api/admin/libraries/%d", labels.ID), map[string]any{"name": "Label Folders"}, 200, nil)
	e.json("PATCH", fmt.Sprintf("/api/admin/libraries/%d", labels.ID), map[string]any{"name": "NEW"}, 409, nil)
	e.json("POST", "/api/admin/libraries/order", map[string]any{"ids": []int{created.ID, labels.ID, libs["Months"].ID}}, 200, nil)
	var pub []struct {
		Name         string `json:"name"`
		RootFolderID *int64 `json:"rootFolderId"`
	}
	e.json("GET", "/api/libraries", nil, 200, &pub)
	if len(pub) != 3 || pub[0].Name != "New" || pub[1].Name != "Label Folders" {
		t.Fatalf("public libraries: %+v", pub)
	}
	var root struct {
		Name string `json:"name"`
	}
	e.json("GET", fmt.Sprintf("/api/folders/%d", *pub[1].RootFolderID), nil, 200, &root)
	if root.Name != "Label Folders" {
		t.Fatalf("root folder name: %q", root.Name)
	}

	// removing the second root drops its tracks right away, the first root's stay
	e.json("PATCH", fmt.Sprintf("/api/admin/libraries/%d", labels.ID), map[string]any{"roots": []string{labels.Roots[0]}}, 200, nil)
	after := list()["Label Folders"]
	if len(after.Roots) != 1 || after.Tracks != labels.Tracks-1 || after.Releases != labels.Releases-1 {
		t.Fatalf("after removing labels_b: %+v (before %d tracks)", after, labels.Tracks)
	}
	e.json("PATCH", fmt.Sprintf("/api/admin/libraries/%d", labels.ID), map[string]any{"labelDirs": false}, 200, nil)
	if list()["Label Folders"].LabelDirs {
		t.Fatal("labelDirs not switched off")
	}

	// delete
	e.json("DELETE", fmt.Sprintf("/api/admin/libraries/%d", created.ID), nil, 200, nil)
	e.json("DELETE", fmt.Sprintf("/api/admin/libraries/%d", created.ID), nil, 404, nil)
	if l := list(); len(l) != 2 {
		t.Fatalf("after delete: %+v", l)
	}
}
