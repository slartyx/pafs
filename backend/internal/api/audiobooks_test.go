package api_test

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/scanner"
)

type bookProgress struct {
	FolderID   int64  `json:"folderId"`
	TrackID    *int64 `json:"trackId"`
	PositionMs int64  `json:"positionMs"`
	ElapsedMs  int64  `json:"elapsedMs"`
	Finished   bool   `json:"finished"`
	TrackIndex int    `json:"trackIndex"`
}

type bookEnv struct {
	*env
	lib, musicLib  int
	long, single   int64   // the book with three chapters, the book in one file
	ch             []int64 // the chapters of long, in order
	one            int64   // the track of single
	author         string  // the artist of long
	musicTrack     int64
	musicReleases  int64
	bookReleaseIDs []int64
}

const bookMin = 60_000 // ms

// bookSetup adds an audiobook library with two books to the test library: one with three chapters
// of 10 minutes (the last on a second disc), one in a single file of an hour.
func bookSetup(t *testing.T) *bookEnv {
	e := genSetup(t)
	ctx := context.Background()
	books := filepath.Join(e.root, "books")
	long := filepath.Join(books, "crime", "Jane_Doe-A_Long_Case-WEB-2020-GRP")
	write(t, filepath.Join(long, "CD1", "101-jane_doe-chapter_one.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(long, "CD1", "102-jane_doe-chapter_two.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(long, "CD2", "201-jane_doe-chapter_three.mp3"), randomBytes(8<<10))
	os.MkdirAll(filepath.Join(long, "[ZS] - ( 3F - 0.1MB - COMPLETE - Krimi 2020 ) - [ZS]"), 0o755)
	single := filepath.Join(books, "scifi", "John_Roe-One_File-WEB-2019-GRP")
	write(t, filepath.Join(single, "01-john_roe-one_file.mp3"), randomBytes(8<<10))
	write(t, filepath.Join(single, "00-john_roe-one_file.nfo"), []byte("Label......: Some Publisher\n"))

	b := &bookEnv{env: e}
	e.pool.QueryRow(ctx, `SELECT count(*) FROM folders WHERE is_release`).Scan(&b.musicReleases)
	var created struct {
		ID int `json:"id"`
	}
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "Books", "roots": []string{books}, "kind": "audiobook"}, 201, &created)
	e.json("POST", "/api/admin/libraries", map[string]any{"name": "Bad", "roots": []string{books}, "kind": "podcast"}, 400, nil)
	b.lib = created.ID
	if err := e.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	// the test files are no real audio: give them a length, as the tags would
	if _, err := e.pool.Exec(ctx, `UPDATE tracks t SET duration_ms = CASE WHEN f.path LIKE 'scifi/%' THEN 3600000 ELSE 600000 END
		FROM folders f WHERE f.id = t.folder_id AND f.library_id = $1`, b.lib); err != nil {
		t.Fatal(err)
	}
	if err := e.sc.Recount(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE library_id = $1 AND name LIKE 'Jane_Doe%'`, b.lib).Scan(&b.long); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE library_id = $1 AND name LIKE 'John_Roe%'`, b.lib).Scan(&b.single); err != nil {
		t.Fatal(err)
	}
	rows, _ := e.pool.Query(ctx, `SELECT t.id FROM tracks t JOIN folders f ON f.id = t.folder_id
		WHERE f.parent_id = $1 ORDER BY f.path, t.file_sort`, b.long)
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		b.ch = append(b.ch, id)
	}
	if len(b.ch) != 3 {
		t.Fatalf("chapters: %v", b.ch)
	}
	e.pool.QueryRow(ctx, `SELECT id FROM tracks WHERE folder_id = $1`, b.single).Scan(&b.one)
	e.pool.QueryRow(ctx, `SELECT a.name FROM folders f JOIN artists a ON a.id = f.artist_id WHERE f.id = $1`, b.long).Scan(&b.author)
	if b.author == "" {
		t.Fatal("the book has no artist")
	}
	e.pool.QueryRow(ctx, `SELECT t.id, f.library_id FROM tracks t JOIN folders f ON f.id = t.folder_id WHERE f.library_id <> $1 LIMIT 1`, b.lib).
		Scan(&b.musicTrack, &b.musicLib)
	b.bookReleaseIDs = []int64{b.long, b.single}
	return b
}

func (b *bookEnv) progress(folder int64) *bookProgress {
	b.t.Helper()
	var p *bookProgress
	b.json("GET", "/api/folders/"+strconv.FormatInt(folder, 10)+"/progress", nil, 200, &p)
	return p
}

func (b *bookEnv) report(track, pos int64, ended bool) *bookProgress {
	b.t.Helper()
	var p *bookProgress
	b.json("POST", "/api/audiobooks/progress", map[string]any{"trackId": track, "positionMs": pos, "ended": ended}, 200, &p)
	return p
}

// Audiobook libraries stay out of the music views.
func TestAudiobookSeparation(t *testing.T) {
	b := bookSetup(t)
	ctx := context.Background()

	var libs []struct {
		ID   int    `json:"id"`
		Kind string `json:"kind"`
	}
	b.json("GET", "/api/libraries", nil, 200, &libs)
	for _, l := range libs {
		if want := map[bool]string{true: "audiobook", false: "music"}[l.ID == b.lib]; l.Kind != want {
			t.Fatalf("library %d: kind %q, want %q", l.ID, l.Kind, want)
		}
	}
	var sys struct {
		Libraries []struct {
			ID   int    `json:"id"`
			Kind string `json:"kind"`
		} `json:"libraries"`
	}
	b.json("GET", "/api/system", nil, 200, &sys)
	if i := slices.IndexFunc(sys.Libraries, func(l struct {
		ID   int    `json:"id"`
		Kind string `json:"kind"`
	}) bool {
		return l.ID == b.lib
	}); i < 0 || sys.Libraries[i].Kind != "audiobook" {
		t.Fatalf("system: %+v", sys.Libraries)
	}

	// genres: Krimi is in /api/audiobooks/genres, not in the music genres (/api/genres)
	type count struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	var genres, bookGenres []count
	b.json("GET", "/api/genres", nil, 200, &genres)
	b.json("GET", "/api/audiobooks/genres", nil, 200, &bookGenres)
	if slices.ContainsFunc(genres, func(c count) bool { return c.Name == "Krimi" }) {
		t.Fatalf("music genres contain an audiobook genre: %+v", genres)
	}
	if !slices.ContainsFunc(bookGenres, func(c count) bool { return c.Name == "Krimi" && c.Count == 1 }) {
		t.Fatalf("audiobook genres: %+v, want Krimi(1)", bookGenres)
	}
	var seriesList struct {
		Total       int `json:"total"`
		SingleCount int `json:"singleCount"`
		Items       []struct {
			Key   string `json:"key"`
			Name  string `json:"name"`
			Count int    `json:"count"`
		} `json:"items"`
	}
	b.json("GET", "/api/audiobooks/series", nil, 200, &seriesList)
	if seriesList.Total != 2 || seriesList.SingleCount != 2 || len(seriesList.Items) != 0 {
		t.Fatalf("audiobook series (2 single books): %+v", seriesList)
	}
	var opts struct {
		Libraries []struct{ ID int }
		Genres    []count
	}
	b.json("GET", "/api/generator/options", nil, 200, &opts)
	if slices.ContainsFunc(opts.Genres, func(c count) bool { return c.Name == "Krimi" }) ||
		slices.ContainsFunc(opts.Libraries, func(l struct{ ID int }) bool { return l.ID == b.lib }) {
		t.Fatalf("generator options offer audiobooks: %+v", opts)
	}

	// releases: the music releases only
	var rels page[folder]
	b.json("GET", "/api/releases?limit=1000", nil, 200, &rels)
	if rels.Total == nil || *rels.Total != b.musicReleases || slices.ContainsFunc(rels.Items, func(f folder) bool { return f.Library == "Books" }) {
		t.Fatalf("releases: total %v, want %d", rels.Total, b.musicReleases)
	}

	// the author is no artist of the music lists, but kept with book_count; no label from the NFO
	var artists page[struct {
		Name string `json:"name"`
	}]
	b.json("GET", "/api/artists?limit=1000", nil, 200, &artists)
	for _, a := range artists.Items {
		if a.Name == b.author {
			t.Fatalf("the author %q is in the artist list", b.author)
		}
	}
	var relCount, bookCount, labels int
	b.pool.QueryRow(ctx, `SELECT release_count, book_count FROM artists WHERE name = $1`, b.author).Scan(&relCount, &bookCount)
	b.pool.QueryRow(ctx, `SELECT count(*) FROM folders WHERE library_id = $1 AND label_id IS NOT NULL`, b.lib).Scan(&labels)
	if relCount != 0 || bookCount != 1 || labels != 0 {
		t.Fatalf("author: %d releases, %d books; %d books with a label", relCount, bookCount, labels)
	}
	var pub int
	b.pool.QueryRow(ctx, `SELECT count(*) FROM labels WHERE name ILIKE 'Some Publisher%'`).Scan(&pub)
	if pub != 0 {
		t.Fatal("the publisher became a label")
	}

	// generator: no chapter without a library; the audiobook library can be named
	var d struct {
		Tracks []struct {
			ID        int64 `json:"id"`
			LibraryID int   `json:"libraryId"`
		} `json:"tracks"`
		Releases        []folder `json:"releases"`
		MatchedReleases int64    `json:"matchedReleases"`
	}
	b.json("POST", "/api/generator/run", map[string]any{"max": 2000, "mode": "tracks"}, 200, &d)
	for _, tr := range d.Tracks {
		if tr.LibraryID == b.lib || tr.LibraryID == 0 {
			t.Fatalf("generator drew track %d of library %d", tr.ID, tr.LibraryID)
		}
	}
	if d.MatchedReleases != b.musicReleases {
		t.Fatalf("generator matched %d releases, want %d", d.MatchedReleases, b.musicReleases)
	}
	b.json("POST", "/api/generator/run", map[string]any{"max": 2000, "mode": "tracks", "library": b.lib}, 200, &d)
	if len(d.Tracks) != 4 {
		t.Fatalf("generator on the audiobook library: %d tracks, want 4", len(d.Tracks))
	}

	// no history for chapters
	var counted struct {
		Counted bool `json:"counted"`
	}
	b.json("POST", "/api/plays", map[string]any{"trackId": b.ch[0]}, 201, &counted)
	if counted.Counted {
		t.Fatal("a chapter was counted as a play")
	}
	b.json("POST", "/api/plays", map[string]any{"trackId": b.musicTrack}, 201, &counted)
	if !counted.Counted {
		t.Fatal("a music track was not counted")
	}

	// the search still finds audiobooks
	var found page[folder]
	b.json("GET", "/api/search/releases?q=long+case", nil, 200, &found)
	if len(found.Items) != 1 || found.Items[0].ID != b.long {
		t.Fatalf("search: %+v", found.Items)
	}

	// music <-> audiobook follows at once
	path := "/api/admin/libraries/" + strconv.Itoa(b.lib)
	b.json("PATCH", path, map[string]any{"kind": "music"}, 200, nil)
	b.pool.QueryRow(ctx, `SELECT release_count, book_count FROM artists WHERE name = $1`, b.author).Scan(&relCount, &bookCount)
	if relCount != 1 || bookCount != 0 {
		t.Fatalf("as a music library: %d releases, %d books", relCount, bookCount)
	}
	b.json("GET", "/api/genres", nil, 200, &genres)
	if !slices.ContainsFunc(genres, func(c count) bool { return c.Name == "Krimi" }) {
		t.Fatal("as a music library its genre is missing")
	}
	b.json("PATCH", path, map[string]any{"kind": "audiobook"}, 200, nil)
	b.json("PATCH", path, map[string]any{"kind": "radio"}, 400, nil)
	b.pool.QueryRow(ctx, `SELECT release_count, book_count FROM artists WHERE name = $1`, b.author).Scan(&relCount, &bookCount)
	if relCount != 0 || bookCount != 1 {
		t.Fatalf("back as an audiobook library: %d releases, %d books", relCount, bookCount)
	}
	// a scan keeps it that way
	if err := b.sc.Run(ctx, scanner.Complete); err != nil {
		t.Fatal(err)
	}
	b.pool.QueryRow(ctx, `SELECT release_count, book_count FROM artists WHERE name = $1`, b.author).Scan(&relCount, &bookCount)
	b.pool.QueryRow(ctx, `SELECT count(*) FROM folders WHERE library_id = $1 AND label_id IS NOT NULL`, b.lib).Scan(&labels)
	if relCount != 0 || bookCount != 1 || labels != 0 {
		t.Fatalf("after a full scan: %d releases, %d books, %d labels", relCount, bookCount, labels)
	}
}

// The listening position: heartbeats of the web player, the catalog and the manual actions.
func TestAudiobookProgress(t *testing.T) {
	b := bookSetup(t)

	if p := b.progress(b.long); p != nil {
		t.Fatalf("progress before any play: %+v", p)
	}
	if p := b.report(b.musicTrack, 5000, false); p != nil {
		t.Fatalf("a music track got a position: %+v", p)
	}
	b.json("POST", "/api/audiobooks/progress", map[string]any{"trackId": b.ch[0], "positionMs": -1}, 400, nil)

	// chapter 2 at 2:00: the first chapter (10 min) lies before it
	p := b.report(b.ch[1], 2*bookMin, false)
	if p == nil || p.FolderID != b.long || p.TrackID == nil || *p.TrackID != b.ch[1] || p.PositionMs != 2*bookMin || p.ElapsedMs != 12*bookMin || p.Finished {
		t.Fatalf("chapter 2: %+v", p)
	}
	// chapter 3 is on the second disc: both chapters of the first lie before it
	if p = b.report(b.ch[2], bookMin, false); p.ElapsedMs != 21*bookMin || p.TrackIndex != 3 {
		t.Fatalf("chapter 3: %+v", p)
	}
	b.report(b.ch[1], 2*bookMin, false)

	var cont []struct {
		ID         int64        `json:"id"`
		DurationMs int64        `json:"durationMs"`
		RelTracks  int          `json:"relTracks"`
		Series     string       `json:"series"`
		Progress   bookProgress `json:"progress"`
	}
	b.json("GET", "/api/audiobooks/continue", nil, 200, &cont)
	if len(cont) != 1 || cont[0].ID != b.long || cont[0].Progress.TrackIndex != 2 || cont[0].RelTracks != 3 || cont[0].DurationMs != 30*bookMin ||
		cont[0].Progress.ElapsedMs != 12*bookMin || cont[0].Series != "jane doe" {
		t.Fatalf("continue listening: %+v", cont)
	}
	var all []bookProgress
	b.json("GET", "/api/audiobooks/progress", nil, 200, &all)
	if len(all) != 1 || all[0].FolderID != b.long {
		t.Fatalf("all progress: %+v", all)
	}

	// the catalog: status, series, text, sort
	list := func(query string) []int64 {
		t.Helper()
		var pg page[folder]
		b.json("GET", "/api/audiobooks?"+query, nil, 200, &pg)
		ids := []int64{}
		for _, f := range pg.Items {
			ids = append(ids, f.ID)
		}
		if pg.Total == nil || int(*pg.Total) != len(ids) {
			t.Fatalf("audiobooks?%s: total %v, %d items", query, pg.Total, len(ids))
		}
		return ids
	}
	for query, want := range map[string][]int64{
		"":                {b.long, b.single},
		"status=progress": {b.long},
		"status=unplayed": {b.single},
		"status=finished": {},
		"series=_single":  {b.long, b.single},
		"series=missing":  {},
		"q=one+file":      {b.single},
		"q=nothing":       {},
		"sort=duration":   {b.single, b.long},
		"sort=year":       {b.long, b.single},
		"sort=added":      list("sort=added"),
	} {
		if got := list(query); !slices.Equal(got, want) {
			t.Errorf("audiobooks?%s: %v, want %v", query, got, want)
		}
	}
	b.json("GET", "/api/audiobooks?status=nope", nil, 400, nil)
	// keyset pages
	for _, sort := range []string{"name", "added", "duration", "year"} {
		var seen []int64
		cursor := ""
		for range 5 {
			var pg page[folder]
			b.json("GET", "/api/audiobooks?limit=1&sort="+sort+cursor, nil, 200, &pg)
			for _, f := range pg.Items {
				seen = append(seen, f.ID)
			}
			if pg.Next == nil {
				break
			}
			cursor = "&cursor=" + *pg.Next
		}
		if !slices.Equal(seen, list("sort="+sort)) {
			t.Errorf("sort=%s paged: %v", sort, seen)
		}
	}

	// the end of the last chapter finishes the book; a late pause right after it keeps it finished
	if p = b.report(b.ch[2], 10*bookMin-300, true); !p.Finished || p.ElapsedMs != 30*bookMin {
		t.Fatalf("ended: %+v", p)
	}
	if p = b.report(b.ch[2], 10*bookMin-15_000, false); !p.Finished {
		t.Fatalf("late pause after the end: %+v", p)
	}
	if got := list("status=finished"); !slices.Equal(got, []int64{b.long}) {
		t.Fatalf("finished: %v", got)
	}
	b.json("GET", "/api/audiobooks/continue", nil, 200, &cont)
	if len(cont) != 0 {
		t.Fatalf("a finished book is in continue listening: %+v", cont)
	}
	// from the start again
	if p = b.report(b.ch[0], 0, false); p.Finished || p.ElapsedMs != 0 {
		t.Fatalf("from the start: %+v", p)
	}
	if got := list("status=unplayed"); !slices.Equal(got, []int64{b.long, b.single}) {
		t.Fatalf("unplayed: %v", got)
	}

	// mark finished, reset
	path := "/api/folders/" + strconv.FormatInt(b.single, 10) + "/progress"
	b.json("PUT", path, map[string]any{"finished": true}, 200, &p)
	if !p.Finished || p.TrackID != nil {
		t.Fatalf("mark finished: %+v", p)
	}
	b.json("PUT", path, map[string]any{"finished": false}, 400, nil)
	b.json("PUT", "/api/folders/999999/progress", map[string]any{"finished": true}, 404, nil)
	b.report(b.one, 5*bookMin, false)
	b.json("PUT", path, map[string]any{"finished": true}, 200, &p)
	if !p.Finished || p.PositionMs != 5*bookMin {
		t.Fatalf("mark finished keeps the position: %+v", p)
	}
	b.json("DELETE", path, nil, 200, nil)
	if p := b.progress(b.single); p != nil {
		t.Fatalf("after the reset: %+v", p)
	}

	// the genre: a placeholder tag ("Speech") is none; with online covers off nothing is asked,
	// a stored genre is no source (it is worked out anew on every run)
	ctx := context.Background()
	var mu sync.Mutex
	var terms []string // the handler runs in the server's goroutines
	asked := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(terms)
	}
	itunes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" && r.URL.Query().Get("media") == "audiobook" && r.URL.Query().Get("country") == "de" {
			mu.Lock()
			terms = append(terms, r.URL.Query().Get("term"))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			// a book of another author first: "Roe" is no word of it
			w.Write([]byte(`{"resultCount":2,"results":[
				{"artistName":"Roeland Adler","collectionName":"Something Else","primaryGenreName":"Sachbücher"},
				{"artistName":"John Roe","collectionName":"One File","primaryGenreName":"Sci-Fi und Fantasy"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer itunes.Close()
	b.cfg.CoverITunesURL = itunes.URL
	genreOf := func(id int64) (genre string, askedAt bool) {
		t.Helper()
		if err := b.pool.QueryRow(ctx, `SELECT coalesce(genre, ''), genre_online_at IS NOT NULL FROM folders WHERE id = $1`, id).Scan(&genre, &askedAt); err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := b.pool.Exec(ctx, `UPDATE folders SET genre = 'Sachbuch & Ratgeber' WHERE id = $1`, b.single); err != nil {
		t.Fatal(err)
	}
	if err := b.sc.Run(ctx, scanner.Quick); err != nil { // online covers off (no sources)
		t.Fatal(err)
	}
	if g, a := genreOf(b.single); g != "" || a || len(asked()) > 0 {
		t.Fatalf("online off: genre %q, asked %v %v; want none", g, a, asked())
	}
	var detail struct {
		Genre *string `json:"genre"`
	}
	if g, _ := genreOf(b.long); g != "Krimi" { // the [ZS] genre
		t.Fatalf("genre from the [ZS] dir: %q, want Krimi", g)
	}

	b.cfg.CoverSources = []string{"itunes"}
	if err := b.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, a := genreOf(b.single); a {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("itunes was not asked (asked %v)", asked())
		}
	}
	if g, _ := genreOf(b.single); g != "Sci-Fi" {
		t.Fatalf("genre from itunes: %q, want Sci-Fi (asked %v)", g, asked())
	}
	b.json("GET", "/api/folders/"+strconv.FormatInt(b.single, 10), nil, 200, &detail)
	if detail.Genre == nil || *detail.Genre != "Sci-Fi" {
		t.Fatalf("folder genre: %v, want Sci-Fi", detail.Genre)
	}
	if got := list("genre=Sci-Fi"); !slices.Equal(got, []int64{b.single}) {
		t.Fatalf("audiobooks?genre=Sci-Fi: %v, want [%d]", got, b.single)
	}
	if got := list("q=sci-fi"); !slices.Equal(got, []int64{b.single}) {
		t.Fatalf("audiobooks?q=sci-fi: %v, want [%d]", got, b.single)
	}
	var genreCounts []struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	b.json("GET", "/api/audiobooks/genres", nil, 200, &genreCounts)
	if len(genreCounts) != 2 {
		t.Fatalf("audiobooks/genres: %+v, want 2 genres (Krimi, Sci-Fi)", genreCounts)
	}
	// asked once: the next scan keeps the answer and asks no more
	n := len(asked())
	if err := b.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if g, _ := genreOf(b.single); g != "Sci-Fi" || len(asked()) != n {
		t.Fatalf("after another scan: genre %q, asked %d more times", g, len(asked())-n)
	}
}

// Series detection (> 3 books), sub-series separation, natural episode sorting and finished counts.
func TestAudiobookSeries(t *testing.T) {
	b := bookSetup(t)
	ctx := context.Background()
	books := filepath.Join(b.root, "books")

	for _, dir := range []string{
		"Alfred_Hitchcock_-_Die_drei_Fragezeichen_-_001_-_Super-Papagei-DE-1979-GRP",
		"Die_drei_Fragezeichen_-_002_-_Phantomsee-DE-1979-GRP",
		"Die_drei_Fragezeichen-F010-Fluesternde_Mumie-DE-1980-GRP",
		"Die_drei_Fragezeichen_-_Folge_100_-_Toteninsel-DE-2001-GRP",
		"Die_drei_Fragezeichen_Kids-F005-Flucht_in_die_Zukunft-DE-2005-GRP",
	} {
		write(t, filepath.Join(books, dir, "01-part.mp3"), randomBytes(8<<10))
	}
	if err := b.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	// Normalize initial timestamps so rel_year and episode order are deterministic
	if _, err := b.pool.Exec(ctx, `UPDATE folders SET added_at = '2026-01-01T00:00:00Z', dir_mtime = '2026-01-01T00:00:00Z' WHERE library_id = $1`, b.lib); err != nil {
		t.Fatal(err)
	}

	type seriesItem struct {
		Key        string `json:"key"`
		Name       string `json:"name"`
		Count      int    `json:"count"`
		Finished   int    `json:"finished"`
		MaxEpisode int    `json:"maxEpisode"`
		CoverID    int64  `json:"coverId"`
	}
	type seriesResp struct {
		Total          int          `json:"total"`
		Finished       int          `json:"finished"`
		SingleCount    int          `json:"singleCount"`
		SingleFinished int          `json:"singleFinished"`
		Items          []seriesItem `json:"items"`
	}
	var sr seriesResp
	b.json("GET", "/api/audiobooks/series", nil, 200, &sr)
	// 4 Die drei ??? books -> series; 2 initial books + 1 Kids book = 3 single books
	if sr.Total != 7 || sr.SingleCount != 3 || len(sr.Items) != 1 ||
		sr.Items[0].Key != "diedreifragezeichen" || sr.Items[0].Name != "die drei ???" ||
		sr.Items[0].Count != 4 || sr.Items[0].Finished != 0 || sr.Items[0].MaxEpisode != 100 {
		t.Fatalf("series list: %+v", sr)
	}

	// natural episode order (1, 2, 10, 100) and keyset pagination
	var pg page[folder]
	b.json("GET", "/api/audiobooks?series=diedreifragezeichen&sort=name", nil, 200, &pg)
	var gotEps []int
	for _, f := range pg.Items {
		if f.Series != "die drei ???" || f.SeriesKey != "diedreifragezeichen" {
			t.Fatalf("folder %q series = %q (%q), want die drei ??? (diedreifragezeichen)", f.Name, f.Series, f.SeriesKey)
		}
		gotEps = append(gotEps, f.Episode)
	}
	if !slices.Equal(gotEps, []int{1, 2, 10, 100}) {
		t.Fatalf("episodes in series order: %v, want [1 2 10 100]", gotEps)
	}
	ep100ID := pg.Items[3].ID
	if sr.Items[0].CoverID != ep100ID {
		t.Fatalf("initial series CoverID = %d, want newest episode 100 (%d)", sr.Items[0].CoverID, ep100ID)
	}

	// single folder detail returns series, seriesKey, episode, and libraryKind
	var det folder
	b.json("GET", "/api/folders/"+strconv.FormatInt(ep100ID, 10), nil, 200, &det)
	if det.Series != "die drei ???" || det.SeriesKey != "diedreifragezeichen" || det.Episode != 100 || det.LibraryKind != "audiobook" {
		t.Fatalf("folder detail: %+v", det)
	}

	// filtering by seriesKey works even for authors/sub-series with <= 3 books
	var singleAuthorPg page[folder]
	b.json("GET", "/api/audiobooks?series=janedoe&sort=name", nil, 200, &singleAuthorPg)
	if len(singleAuthorPg.Items) != 1 || singleAuthorPg.Items[0].ID != b.long || singleAuthorPg.Items[0].SeriesKey != "janedoe" {
		t.Fatalf("audiobooks?series=janedoe: %+v", singleAuthorPg.Items)
	}
	var kidsPg page[folder]
	b.json("GET", "/api/audiobooks?series=diedreifragezeichenkids&sort=name", nil, 200, &kidsPg)
	if len(kidsPg.Items) != 1 || kidsPg.Items[0].Episode != 5 {
		t.Fatalf("audiobooks?series=diedreifragezeichenkids: %+v", kidsPg.Items)
	}

	// jumpEp=10 starts at episode 10 and continues through 100
	var jumpEpPg page[folder]
	b.json("GET", "/api/audiobooks?series=diedreifragezeichen&sort=name&jumpEp=10", nil, 200, &jumpEpPg)
	var jumpEps []int
	for _, f := range jumpEpPg.Items {
		jumpEps = append(jumpEps, f.Episode)
	}
	if !slices.Equal(jumpEps, []int{10, 100}) {
		t.Fatalf("jumpEp=10 episodes: %v, want [10 100]", jumpEps)
	}

	// jump=j in catalog starts at sort_name >= 'j' (Jane_Doe, John_Roe) and continues to the end
	var jumpCharPg page[folder]
	b.json("GET", "/api/audiobooks?sort=name&jump=j", nil, 200, &jumpCharPg)
	if len(jumpCharPg.Items) != 2 {
		t.Fatalf("jump=j items: %d, want 2 (Jane_Doe, John_Roe)", len(jumpCharPg.Items))
	}

	// letter index of the catalog: counts per first letter, empty letters left out, sum = total
	type bookIndex struct {
		Total      int64 `json:"total"`
		MaxEpisode int   `json:"maxEpisode"`
		Letters    []struct {
			Name  string `json:"name"`
			Count int64  `json:"count"`
		} `json:"letters"`
	}
	var bi bookIndex
	b.json("GET", "/api/audiobooks/index", nil, 200, &bi)
	var sum, jCount int64
	for _, l := range bi.Letters {
		if l.Count <= 0 {
			t.Fatalf("index has an empty letter: %+v", bi)
		}
		sum += l.Count
		if l.Name == "j" {
			jCount = l.Count
		}
	}
	if bi.Total != 7 || sum != 7 || jCount != 2 {
		t.Fatalf("index: %+v (sum %d, j %d), want total 7 and j 2", bi, sum, jCount)
	}
	b.json("GET", "/api/audiobooks/index?series=diedreifragezeichen", nil, 200, &bi)
	if bi.Total != 4 || bi.MaxEpisode != 100 {
		t.Fatalf("series index: %+v, want total 4, maxEpisode 100", bi)
	}
	b.json("GET", "/api/audiobooks/index?series=nosuchseries", nil, 200, &bi)
	if bi.Total != 0 || len(bi.Letters) != 0 {
		t.Fatalf("unknown series index: %+v", bi)
	}
	b.json("GET", "/api/audiobooks/index?status=bogus", nil, 400, nil)

	var pagedEps []int
	cursor := ""
	for range 6 {
		var p1 page[folder]
		b.json("GET", "/api/audiobooks?series=diedreifragezeichen&sort=name&limit=1"+cursor, nil, 200, &p1)
		for _, f := range p1.Items {
			pagedEps = append(pagedEps, f.Episode)
		}
		if p1.Next == nil {
			break
		}
		cursor = "&cursor=" + *p1.Next
	}
	if !slices.Equal(pagedEps, []int{1, 2, 10, 100}) {
		t.Fatalf("paged episodes: %v, want [1 2 10 100]", pagedEps)
	}

	// mark one episode finished -> series finished count updates immediately
	b.json("PUT", "/api/folders/"+strconv.FormatInt(pg.Items[0].ID, 10)+"/progress", map[string]any{"finished": true}, 200, nil)
	b.json("GET", "/api/audiobooks/series", nil, 200, &sr)
	if sr.Finished != 1 || sr.Items[0].Finished != 1 {
		t.Fatalf("series after marking finished: %+v", sr)
	}

	// even when episode 100 has a known cached cover, adding a newer release (episode 105) switches CoverID immediately
	if _, err := b.pool.Exec(ctx, `UPDATE folders SET cover = 'file:0/cover.jpg' WHERE id = $1`, ep100ID); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(books, "Die_drei_Fragezeichen_-_Folge_105_-_Der_Nebelberg-DE-2002-GRP", "01-part.mp3"), randomBytes(8<<10))
	if err := b.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	var ep105ID int64
	if err := b.pool.QueryRow(ctx, `SELECT id FROM folders WHERE library_id = $1 AND name LIKE '%Folge_105%'`, b.lib).Scan(&ep105ID); err != nil {
		t.Fatal(err)
	}
	b.json("GET", "/api/audiobooks/series", nil, 200, &sr)
	if sr.Items[0].CoverID != ep105ID || sr.Items[0].MaxEpisode != 105 {
		t.Fatalf("series after adding ep 105: CoverID = %d (want %d), MaxEpisode = %d", sr.Items[0].CoverID, ep105ID, sr.Items[0].MaxEpisode)
	}
	// if ep 105 has no cover ('none'), CoverID falls back to ep 100
	if _, err := b.pool.Exec(ctx, `UPDATE folders SET cover = 'none' WHERE id = $1`, ep105ID); err != nil {
		t.Fatal(err)
	}
	b.json("GET", "/api/audiobooks/series", nil, 200, &sr)
	if sr.Items[0].CoverID != ep100ID {
		t.Fatalf("series after ep 105 has no cover: CoverID = %d, want %d", sr.Items[0].CoverID, ep100ID)
	}
}

type ssBook struct {
	Status string `json:"status"`
	Error  *struct {
		Code int `json:"code"`
	} `json:"error"`
	Bookmarks struct {
		Bookmark []struct {
			Position int64 `json:"position"`
			Entry    struct {
				ID string `json:"id"`
			} `json:"entry"`
		} `json:"bookmark"`
	} `json:"bookmarks"`
	Album struct {
		Song []ssBookSong `json:"song"`
	} `json:"album"`
	Directory struct {
		Child []ssBookSong `json:"child"`
	} `json:"directory"`
	AlbumList2 struct {
		Album []struct {
			ID string `json:"id"`
		} `json:"album"`
	} `json:"albumList2"`
	Playlists struct {
		Playlist []struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			SongCount int    `json:"songCount"`
			CoverArt  string `json:"coverArt"`
		} `json:"playlist"`
	} `json:"playlists"`
	Playlist struct {
		ID    string       `json:"id"`
		Entry []ssBookSong `json:"entry"`
	} `json:"playlist"`
	RandomSongs struct {
		Song []ssBookSong `json:"song"`
	} `json:"randomSongs"`
	Genres struct {
		Genre []struct {
			Value string `json:"value"`
		} `json:"genre"`
	} `json:"genres"`
	Artists struct {
		Index []struct {
			Artist []struct {
				Name       string `json:"name"`
				AlbumCount int    `json:"albumCount"`
			} `json:"artist"`
		} `json:"index"`
	} `json:"artists"`
	SearchResult3 struct {
		Artist []struct {
			Name string `json:"name"`
		} `json:"artist"`
		Album []struct {
			ID string `json:"id"`
		} `json:"album"`
	} `json:"searchResult3"`
}

type ssBookSong struct {
	ID               string `json:"id"`
	AlbumID          string `json:"albumId"`
	BookmarkPosition int64  `json:"bookmarkPosition"`
}

// Subsonic apps: bookmarks, the play queue and scrobbles are the listening position.
func TestAudiobookSubsonic(t *testing.T) {
	b := bookSetup(t)
	ctx := context.Background()
	b.json("PUT", "/api/me/subsonic", map[string]string{"password": "my phone pw 1"}, 200, nil)
	sum := md5.Sum([]byte("my phone pw 1" + "s4lt"))
	call := func(method string, kv ...string) ssBook {
		t.Helper()
		p := url.Values{"u": {"tester"}, "t": {hex.EncodeToString(sum[:])}, "s": {"s4lt"}, "f": {"json"}, "c": {"testapp"}}
		for i := 0; i+1 < len(kv); i += 2 {
			p.Add(kv[i], kv[i+1])
		}
		resp, err := http.Get(b.srv.URL + "/rest/" + method + "?" + p.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]ssBook
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		r := out["subsonic-response"]
		if r.Status != "ok" {
			t.Fatalf("%s %v: %+v", method, kv, r.Error)
		}
		return r
	}
	tid := func(id int64) string { return "t" + strconv.FormatInt(id, 10) }
	did := func(id int64) string { return "d" + strconv.FormatInt(id, 10) }
	lib, musicLib := strconv.Itoa(b.lib), strconv.Itoa(b.musicLib)
	check := func(what string, folder int64, track int64, pos, elapsed int64, finished bool) {
		t.Helper()
		p := b.progress(folder)
		if p == nil || p.TrackID == nil || *p.TrackID != track || p.PositionMs != pos || p.ElapsedMs != elapsed || p.Finished != finished {
			t.Fatalf("%s: %+v, want track %d at %d (elapsed %d, finished %v)", what, p, track, pos, elapsed, finished)
		}
	}

	// bookmarks
	if n := len(call("getBookmarks").Bookmarks.Bookmark); n != 0 {
		t.Fatalf("%d bookmarks before any play", n)
	}
	call("createBookmark", "id", tid(b.musicTrack), "position", "5000") // music: accepted, not kept
	call("createBookmark", "id", tid(b.ch[1]), "position", "5000")
	bm := call("getBookmarks").Bookmarks.Bookmark
	if len(bm) != 1 || bm[0].Position != 5000 || bm[0].Entry.ID != tid(b.ch[1]) {
		t.Fatalf("bookmarks: %+v", bm)
	}
	check("createBookmark", b.long, b.ch[1], 5000, 10*bookMin+5000, false)
	var updatedBy string
	b.pool.QueryRow(ctx, `SELECT updated_by FROM audiobook_progress WHERE folder_id = $1`, b.long).Scan(&updatedBy)
	if updatedBy != "testapp" {
		t.Fatalf("updated_by %q", updatedBy)
	}
	// the book in progress is a playlist for the apps: from the current chapter on, ahead of the
	// user's own playlists, with the position on that chapter; it cannot be changed from an app
	b.json("POST", "/api/playlists", map[string]any{"name": "aaa mine"}, 201, nil)
	pls := call("getPlaylists").Playlists.Playlist
	bookPl := "b" + strconv.FormatInt(b.long, 10)
	if len(pls) != 2 || pls[0].ID != bookPl || !strings.HasPrefix(pls[0].Name, "▶ ") || pls[0].SongCount != 2 ||
		pls[0].CoverArt != did(b.long) || pls[1].Name != "aaa mine" {
		t.Fatalf("playlists with the book: %+v", pls)
	}
	if pl := call("getPlaylist", "id", bookPl).Playlist; len(pl.Entry) != 2 || pl.Entry[0].ID != tid(b.ch[1]) ||
		pl.Entry[1].ID != tid(b.ch[2]) || pl.Entry[0].BookmarkPosition != 5000 {
		t.Fatalf("book playlist: %+v", pl)
	}
	refused := func(method string, kv ...string) {
		t.Helper()
		p := url.Values{"u": {"tester"}, "t": {hex.EncodeToString(sum[:])}, "s": {"s4lt"}, "f": {"json"}}
		for i := 0; i+1 < len(kv); i += 2 {
			p.Add(kv[i], kv[i+1])
		}
		resp, err := http.Get(b.srv.URL + "/rest/" + method + "?" + p.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]ssBook
		json.NewDecoder(resp.Body).Decode(&out)
		if out["subsonic-response"].Status != "failed" {
			t.Fatalf("%s %v not refused", method, kv)
		}
	}
	refused("deletePlaylist", "id", bookPl)
	refused("updatePlaylist", "playlistId", bookPl, "songIdToAdd", tid(b.ch[0]))
	refused("createPlaylist", "playlistId", bookPl, "songId", tid(b.ch[0]))
	refused("getPlaylist", "id", "b999999") // not a book in progress
	if pl := call("getPlaylist", "id", bookPl).Playlist; len(pl.Entry) != 2 {
		t.Fatalf("book playlist changed: %+v", pl)
	}
	// the current chapter carries bookmarkPosition in the album and in its dir
	marked := func(songs []ssBookSong) map[string]int64 {
		m := map[string]int64{}
		for _, s := range songs {
			if s.BookmarkPosition != 0 {
				m[s.ID] = s.BookmarkPosition
			}
		}
		return m
	}
	if m := marked(call("getAlbum", "id", did(b.long)).Album.Song); len(m) != 1 || m[tid(b.ch[1])] != 5000 {
		t.Fatalf("getAlbum bookmarkPosition: %v", m)
	}
	var cd1 int64
	b.pool.QueryRow(ctx, `SELECT folder_id FROM tracks WHERE id = $1`, b.ch[1]).Scan(&cd1)
	if m := marked(call("getMusicDirectory", "id", did(cd1)).Directory.Child); len(m) != 1 || m[tid(b.ch[1])] != 5000 {
		t.Fatalf("getMusicDirectory bookmarkPosition: %v", m)
	}
	// deleteBookmark: back to the start of the chapter, the book keeps its place
	call("deleteBookmark", "id", tid(b.ch[0])) // not the current chapter: nothing
	check("deleteBookmark of another chapter", b.long, b.ch[1], 5000, 10*bookMin+5000, false)
	call("deleteBookmark", "id", tid(b.ch[1]))
	check("deleteBookmark", b.long, b.ch[1], 0, 10*bookMin, false)

	// the play queue: exact
	call("savePlayQueue", "id", tid(b.ch[1]), "id", tid(b.ch[2]), "current", tid(b.ch[2]), "position", "30000")
	check("savePlayQueue", b.long, b.ch[2], 30_000, 20*bookMin+30_000, false)
	// scrobble on the last chapter (10 minutes long) after half a minute: not finished
	call("scrobble", "id", tid(b.ch[2]), "submission", "true")
	check("early scrobble on the last chapter", b.long, b.ch[2], 30_000, 20*bookMin+30_000, false)
	// a late scrobble of an earlier chapter does not go back
	call("scrobble", "id", tid(b.ch[0]))
	check("late scrobble of chapter 1", b.long, b.ch[2], 30_000, 20*bookMin+30_000, false)
	// now playing: another chapter moves the book, the same one keeps the position
	call("scrobble", "id", tid(b.ch[1]), "submission", "false")
	check("now playing chapter 2", b.long, b.ch[1], 0, 10*bookMin, false)
	call("savePlayQueue", "id", tid(b.ch[2]), "current", tid(b.ch[2]), "position", "540000")
	call("scrobble", "id", tid(b.ch[2]), "submission", "false")
	check("now playing the same chapter", b.long, b.ch[2], 540_000, 29*bookMin, false)
	// 9 of 10 minutes heard: the scrobble finishes the book
	call("scrobble", "id", tid(b.ch[2]))
	check("scrobble near the end", b.long, b.ch[2], 540_000, 29*bookMin, true)
	for _, p := range call("getPlaylists").Playlists.Playlist {
		if strings.HasPrefix(p.ID, "b") {
			t.Fatalf("playlist of a finished book: %+v", p)
		}
	}
	if n := len(call("getBookmarks").Bookmarks.Bookmark); n != 0 {
		t.Fatalf("%d bookmarks for a finished book", n)
	}

	// a book in one file of an hour: a scrobble after 4 minutes must not finish it
	call("scrobble", "id", tid(b.one), "submission", "false")
	call("scrobble", "id", tid(b.one))
	check("scrobble on a one file book", b.single, b.one, 0, 0, false)
	call("createBookmark", "id", tid(b.one), "position", "60000")

	var plays int
	b.pool.QueryRow(ctx, `SELECT count(*) FROM plays`).Scan(&plays)
	if plays != 0 {
		t.Fatalf("%d plays counted for chapters", plays)
	}

	// continue listening: recent in the audiobook library, the book in progress first
	recent := call("getAlbumList2", "type", "recent", "musicFolderId", lib).AlbumList2.Album
	if len(recent) != 2 || recent[0].ID != did(b.single) || recent[1].ID != did(b.long) {
		t.Fatalf("recent audiobooks: %+v", recent)
	}
	if n := len(call("getAlbumList2", "type", "recent").AlbumList2.Album); n != 0 {
		t.Fatalf("recent without a folder lists %d albums (no music played)", n)
	}
	// random: no audiobook unless its library is asked for
	for range 3 {
		for _, a := range call("getAlbumList2", "type", "random", "size", "500").AlbumList2.Album {
			if a.ID == did(b.long) || a.ID == did(b.single) {
				t.Fatal("a random album is an audiobook")
			}
		}
	}
	if n := len(call("getAlbumList2", "type", "random", "size", "500", "musicFolderId", lib).AlbumList2.Album); n != 2 {
		t.Fatalf("random in the audiobook library: %d", n)
	}
	for _, s := range call("getRandomSongs", "size", "500").RandomSongs.Song {
		if s.AlbumID == did(b.long) || s.AlbumID == did(b.single) {
			t.Fatal("a random song is a chapter")
		}
	}
	if n := len(call("getRandomSongs", "size", "500", "musicFolderId", lib).RandomSongs.Song); n != 4 {
		t.Fatalf("random songs in the audiobook library: %d", n)
	}
	// all albums still hold the audiobooks: apps sync everything without a folder
	if n := len(call("getAlbumList2", "type", "alphabeticalByName", "size", "500").AlbumList2.Album); int64(n) != b.musicReleases+2 {
		t.Fatalf("all albums: %d, want %d", n, b.musicReleases+2)
	}

	// genres and artists per library
	genres := func(kv ...string) []string {
		var out []string
		for _, g := range call("getGenres", kv...).Genres.Genre {
			out = append(out, g.Value)
		}
		return out
	}
	if g := genres("musicFolderId", lib); !slices.Equal(g, []string{"Krimi"}) {
		t.Fatalf("genres of the audiobook library: %v", g)
	}
	if g := genres("musicFolderId", musicLib); slices.Contains(g, "Krimi") {
		t.Fatalf("genres of a music library: %v", g)
	}
	if g := genres(); !slices.Contains(g, "Krimi") {
		t.Fatalf("all genres: %v", g)
	}
	authorAlbums := -1
	for _, ix := range call("getArtists").Artists.Index {
		for _, a := range ix.Artist {
			if a.Name == b.author {
				authorAlbums = a.AlbumCount
			}
		}
	}
	if authorAlbums != 1 {
		t.Fatalf("the author in getArtists: %d albums", authorAlbums)
	}
	names := func(r ssBook) []string {
		var out []string
		for _, a := range r.SearchResult3.Artist {
			out = append(out, a.Name)
		}
		return out
	}
	if n := names(call("search3", "query", "jane doe", "musicFolderId", lib)); !slices.Equal(n, []string{b.author}) {
		t.Fatalf("search3 artists in the audiobook library: %v", n)
	}
	if n := names(call("search3", "query", "jane doe", "musicFolderId", musicLib)); len(n) != 0 {
		t.Fatalf("search3 artists in a music library: %v", n)
	}
	if n := names(call("search3", "query", "jane doe")); !slices.Equal(n, []string{b.author}) {
		t.Fatalf("search3 artists: %v", n)
	}
	if n := len(call("search3", "query", "", "musicFolderId", lib, "artistCount", "500").SearchResult3.Artist); n != 2 {
		t.Fatalf("search3 sync of the audiobook library: %d artists, want 2", n)
	}
}

// An admin sets the genre of a series by hand: it wins for every book, also after a scan, until it
// is reset; other users only read it.
func TestAudiobookSeriesGenre(t *testing.T) {
	b := bookSetup(t)
	ctx := context.Background()
	books := filepath.Join(b.root, "books")
	for _, dir := range []string{
		"Mystic_Tales_-_F01_The_Door-DE-2001-GRP",
		"Mystic_Tales_-_F02_The_Key-DE-2001-GRP",
		"Mystic_Tales_-_F03_The_Wall-DE-2002-GRP",
		"Mystic_Tales_-_F04_The_Wissen-DE-2002-GRP", // a title word only counts in genre fields
	} {
		write(t, filepath.Join(books, "misc", dir, "01-part.mp3"), randomBytes(8<<10))
	}
	if err := b.sc.Run(ctx, scanner.Quick); err != nil {
		t.Fatal(err)
	}
	type seriesGenre struct {
		Key    string `json:"key"`
		Books  int    `json:"books"`
		Genre  string `json:"genre"`
		Manual bool   `json:"manual"`
	}
	const path = "/api/audiobooks/series/mystictales/genre"
	genres := func() map[string]int {
		t.Helper()
		out := map[string]int{}
		rows, err := b.pool.Query(ctx, `SELECT coalesce(genre, '') FROM folders WHERE is_release AND name LIKE 'Mystic_Tales%'`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var g string
			rows.Scan(&g)
			out[g]++
		}
		return out
	}
	var g seriesGenre
	b.json("GET", path, nil, 200, &g)
	if g.Books != 4 || g.Genre != "" || g.Manual {
		t.Fatalf("before: %+v", g)
	}
	b.json("GET", "/api/audiobooks/series/nosuchseries/genre", nil, 404, nil)
	b.json("PUT", path, map[string]string{"genre": "Speech"}, 400, nil)
	b.json("PUT", path, map[string]string{"genre": ""}, 400, nil)
	b.json("PUT", "/api/audiobooks/series/nosuchseries/genre", map[string]string{"genre": "Krimi"}, 404, nil)

	// "fantasy" is spelled as the worked out genres are
	b.json("PUT", path, map[string]string{"genre": " fantasy "}, 200, &g)
	if g.Genre != "Fantasy" || !g.Manual {
		t.Fatalf("set: %+v", g)
	}
	if got := genres(); got["Fantasy"] != 4 {
		t.Fatalf("books after set: %v", got)
	}
	if err := b.sc.Run(ctx, scanner.Complete); err != nil {
		t.Fatal(err)
	}
	if got := genres(); got["Fantasy"] != 4 {
		t.Fatalf("books after a full scan: %v", got)
	}
	var pg page[folder]
	b.json("GET", "/api/audiobooks?series=mystictales&genre=Fantasy", nil, 200, &pg)
	if pg.Total == nil || *pg.Total != 4 {
		t.Fatalf("filter by the set genre: %v", pg.Total)
	}

	// another user reads it, but may not change it
	store := auth.NewStore(b.pool, 0)
	if _, err := store.CreateUser(ctx, "listener", "listener-password", false); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	o := *b.env
	o.client = &http.Client{Jar: jar}
	o.json("POST", "/api/auth/login", map[string]string{"username": "listener", "password": "listener-password"}, 200, nil)
	o.json("GET", path, nil, 200, &g)
	if g.Genre != "Fantasy" || !g.Manual {
		t.Fatalf("read by a user: %+v", g)
	}
	o.json("PUT", path, map[string]string{"genre": "Krimi"}, 403, nil)
	o.json("DELETE", path, nil, 403, nil)

	// reset: back to what is worked out (nothing for these books, online covers are off)
	b.json("DELETE", path, nil, 200, &g)
	if g.Manual || g.Genre != "" {
		t.Fatalf("after the reset: %+v", g)
	}
	if got := genres(); got[""] != 4 {
		t.Fatalf("books after the reset: %v", got)
	}
}
