package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
)

// Every list can be sorted a–z ("name") or by the date of the dir, newest first ("date"); some
// have an order of their own as well ("added" for releases, "fav" for favorites). Each order is a
// keyset: the WHERE condition after the cursor, the ORDER BY and the cursor of a row.

// listSort reads ?sort=; anything not allowed gives the first allowed order.
func listSort(r *http.Request, allowed ...string) string {
	v := r.URL.Query().Get("sort")
	if v == "recent" { // old name of "added"
		v = "added"
	}
	if slices.Contains(allowed, v) {
		return v
	}
	return allowed[0]
}

type folderOrder struct {
	order string
	after func(c cursor, arg func(any) string) string
	key   func(Folder) cursor
}

var folderOrders = map[string]folderOrder{
	"name": {"f.sort_name, f.id", func(c cursor, arg func(any) string) string {
		return fmt.Sprintf("(f.sort_name, f.id) > (%s, %s)", arg(c.K), arg(c.I))
	}, byName},
	"date": {"f.dir_mtime DESC, f.id DESC", func(c cursor, arg func(any) string) string {
		return fmt.Sprintf("(f.dir_mtime, f.id) < (%s, %s)", arg(c.T), arg(c.I))
	}, byMtime},
	"added": {"f.added_at DESC, f.id DESC", func(c cursor, arg func(any) string) string {
		return fmt.Sprintf("(f.added_at, f.id) < (%s, %s)", arg(c.T), arg(c.I))
	}, byAdded},
}

// folderPage reads one page of the folders matching where (args numbered from 1, more joins in
// join) in the order sort.
func (s *Server) folderPage(ctx context.Context, join, where string, args []any, sort string, c cursor, has bool, n int) (Page[Folder], error) {
	o := folderOrders[sort]
	args = args[:len(args):len(args)]
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	sql := join + `WHERE ` + where
	if has {
		sql += ` AND ` + o.after(c, arg)
	}
	sql += ` ORDER BY ` + o.order + ` LIMIT ` + arg(n+1)
	items, err := s.queryFolders(ctx, sql, args...)
	if err != nil {
		return Page[Folder]{}, err
	}
	return page(items, n, o.key), nil
}

// trackDate is the date of the dir a track is in: its release's (also for a disc dir).
const trackDate = `coalesce(p.dir_mtime, f.dir_mtime)`

type trackOrder struct {
	order string
	after func(c cursor, arg func(any) string) string
	key   func(Track) cursor
}

var trackOrders = map[string]trackOrder{
	"name": {"t.sort_key, t.id", func(c cursor, arg func(any) string) string {
		return fmt.Sprintf("(t.sort_key, t.id) > (%s, %s)", arg(c.K), arg(c.I))
	}, func(t Track) cursor { return cursor{K: t.sortKey, I: t.ID} }},
	// newest dir first; within a release in album order (dir path, file name)
	"date": {trackDate + " DESC, f.path, t.file_sort, t.id", func(c cursor, arg func(any) string) string {
		d := arg(c.T)
		return fmt.Sprintf("(%s < %s OR (%s = %s AND (f.path, t.file_sort, t.id) > (%s, %s, %s)))",
			trackDate, d, trackDate, d, arg(c.K), arg(c.K2), arg(c.I))
	}, func(t Track) cursor { return cursor{T: t.Date, K: t.path, K2: t.fileSort, I: t.ID} }},
}

// trackSortPage reads one page of the tracks matching where (on t, f and p; args numbered from 1,
// more joins in join) in the order sort.
func (s *Server) trackSortPage(ctx context.Context, join, where string, args []any, sort string, c cursor, has bool, n int) (Page[Track], error) {
	o := trackOrders[sort]
	args = args[:len(args):len(args)]
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	sql := join + `WHERE ` + where
	if has {
		sql += ` AND ` + o.after(c, arg)
	}
	sql += ` ORDER BY ` + o.order + ` LIMIT ` + arg(n+1)
	items, err := s.queryTracks(ctx, sql, args...)
	if err != nil {
		return Page[Track]{}, err
	}
	return page(items, n, o.key), nil
}
