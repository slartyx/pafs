package api_test

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every list sorts a–z and by dir date (newest first), and pages through the same rows in both.
func TestSortByDate(t *testing.T) {
	e := genSetup(t)
	ctx := context.Background()
	// distinct dir dates: the longer the name, the newer
	if _, err := e.pool.Exec(ctx, `UPDATE folders SET dir_mtime = timestamptz '2020-01-01' + length(name) * interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE artists a SET latest_at = c.d FROM (SELECT artist_id, max(dir_mtime) d FROM folders
		WHERE is_release GROUP BY artist_id) c WHERE c.artist_id = a.id`); err != nil {
		t.Fatal(err)
	}
	type item struct {
		ID      int64     `json:"id"`
		Name    string    `json:"name"`
		Title   string    `json:"title"`
		Release string    `json:"release"`
		Mtime   time.Time `json:"mtime"`
		Date    time.Time `json:"date"`
		Latest  time.Time `json:"latest"`
	}
	// all pages with limit 2 must give the same rows as one big page
	pages := func(path, sort string) []item {
		t.Helper()
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		var one struct{ Items []item }
		e.json("GET", path+sep+"sort="+sort+"&limit=1000", nil, 200, &one)
		var all []item
		cursor := ""
		for range 100 {
			var p struct {
				Items []item
				Next  *string
			}
			e.json("GET", path+sep+"sort="+sort+"&limit=2"+cursor, nil, 200, &p)
			all = append(all, p.Items...)
			if p.Next == nil {
				break
			}
			cursor = "&cursor=" + url.QueryEscape(*p.Next)
		}
		if len(all) != len(one.Items) || len(all) == 0 {
			t.Fatalf("%s sort=%s: %d rows paged, %d in one page", path, sort, len(all), len(one.Items))
		}
		for i := range all {
			if all[i].ID != one.Items[i].ID {
				t.Fatalf("%s sort=%s: row %d differs when paged", path, sort, i)
			}
		}
		return all
	}
	newestFirst := func(path string, date func(item) time.Time) {
		t.Helper()
		items := pages(path, "date")
		if !slices.IsSortedFunc(items, func(a, b item) int { return date(b).Compare(date(a)) }) {
			t.Fatalf("%s: not newest first", path)
		}
	}
	mtime := func(i item) time.Time { return i.Mtime }
	tdate := func(i item) time.Time { return i.Date }

	newestFirst("/api/releases", mtime)
	if names := pages("/api/releases", "name"); names[0].ID == pages("/api/releases", "date")[0].ID {
		t.Fatal("a–z and date give the same first release")
	}
	pages("/api/releases", "added")
	newestFirst("/api/genres/releases?name=Techno", mtime)
	var root int64
	e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE path = 'Label_A_(LA)'`).Scan(&root)
	newestFirst("/api/folders/"+strconv.FormatInt(root, 10)+"/children", mtime)
	var label int64
	e.pool.QueryRow(ctx, `SELECT label_id FROM folders WHERE name LIKE 'Kraftwerk%'`).Scan(&label)
	newestFirst("/api/labels/"+strconv.FormatInt(label, 10)+"/releases", mtime)
	newestFirst("/api/search/releases?q=grp", mtime)
	newestFirst("/api/artists", func(i item) time.Time { return i.Latest })
	pages("/api/artists", "name")

	// tracks: by the date of their release, then in album order
	tracks := pages("/api/search/tracks?q=kraftwerk", "date")
	newestFirst("/api/search/tracks?q=kraftwerk", tdate)
	var kraftwerk []string
	for _, tr := range tracks {
		if strings.HasPrefix(tr.Release, "Kraftwerk") {
			kraftwerk = append(kraftwerk, tr.Title)
		}
	}
	if strings.Join(kraftwerk, ",") != "101-kraftwerk-die roboter,102-kraftwerk-spacelab,201-kraftwerk-das model" {
		t.Fatalf("album order within a release: %v", kraftwerk)
	}
	pages("/api/search/tracks?q=kraftwerk", "name")

	// favorites: when favorited (default), a–z, by date
	for _, id := range []int64{tracks[0].ID, tracks[1].ID, tracks[2].ID} {
		e.json("PUT", "/api/favorites/tracks/"+strconv.FormatInt(id, 10), nil, 200, nil)
	}
	newestFirst("/api/favorites/tracks", tdate)
	pages("/api/favorites/tracks", "name")
	pages("/api/favorites/tracks", "fav")
	e.json("PUT", "/api/favorites/folders/"+strconv.FormatInt(root, 10), nil, 200, nil)
	pages("/api/favorites/folders", "date")
}
