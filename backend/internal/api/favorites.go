package api

import (
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
)

type FavoriteIDs struct {
	Folders []int64 `json:"folders"`
	Tracks  []int64 `json:"tracks"`
	Artists []int64 `json:"artists"`
}

func (s *Server) favoriteIDs(w http.ResponseWriter, r *http.Request) {
	uid := currentUser(r).ID
	res := FavoriteIDs{Folders: []int64{}, Tracks: []int64{}, Artists: []int64{}}
	for _, q := range []struct {
		sql string
		dst *[]int64
	}{
		{`SELECT folder_id FROM fav_folders WHERE user_id = $1`, &res.Folders},
		{`SELECT track_id FROM fav_tracks WHERE user_id = $1`, &res.Tracks},
		{`SELECT artist_id FROM fav_artists WHERE user_id = $1`, &res.Artists},
	} {
		rows, err := s.pool.Query(r.Context(), q.sql, uid)
		if err != nil {
			serverError(w, r, err)
			return
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			serverError(w, r, err)
			return
		}
		if ids != nil {
			*q.dst = ids
		}
	}
	writeJSON(w, 200, res)
}

func (s *Server) favoriteFolders(w http.ResponseWriter, r *http.Request) {
	c, has, err := readCursor(r)
	if err != nil {
		fail(w, 400, "bad cursor")
		return
	}
	uid := currentUser(r).ID
	n := limit(r, 200, 1000)
	if sort := listSort(r, "fav", "name", "date"); sort != "fav" {
		p, err := s.folderPage(r.Context(), "JOIN fav_folders ff ON ff.folder_id = f.id ", "ff.user_id = $1", []any{uid}, sort, c, has, n)
		if err != nil {
			serverError(w, r, err)
			return
		}
		s.favTotal(r, &p.Total, has, "fav_folders", uid)
		writeJSON(w, 200, p)
		return
	}
	sql := `SELECT ` + folderCols + `, ff.created_at` + folderFrom + `JOIN fav_folders ff ON ff.folder_id = f.id WHERE ff.user_id = $1 `
	var rows pgx.Rows
	if has {
		rows, err = s.pool.Query(r.Context(), sql+`AND (ff.created_at, ff.folder_id) < ($2, $3) ORDER BY ff.created_at DESC, ff.folder_id DESC LIMIT $4`, uid, c.T, c.I, n+1)
	} else {
		rows, err = s.pool.Query(r.Context(), sql+`ORDER BY ff.created_at DESC, ff.folder_id DESC LIMIT $2`, uid, n+1)
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, scanFavFolder)
	if err != nil {
		serverError(w, r, err)
		return
	}
	p := page(items, n, func(f Folder) cursor { return cursor{T: f.favAt, I: f.ID} })
	if !has {
		var total int64
		if s.pool.QueryRow(r.Context(), `SELECT count(*) FROM fav_folders WHERE user_id = $1`, uid).Scan(&total) == nil {
			p.Total = &total
		}
	}
	writeJSON(w, 200, p)
}

func (s *Server) favoriteTracks(w http.ResponseWriter, r *http.Request) {
	c, has, err := readCursor(r)
	if err != nil {
		fail(w, 400, "bad cursor")
		return
	}
	uid := currentUser(r).ID
	n := limit(r, 500, 2000)
	if sort := listSort(r, "fav", "name", "date"); sort != "fav" {
		p, err := s.trackSortPage(r.Context(), "JOIN fav_tracks ft ON ft.track_id = t.id ", "ft.user_id = $1", []any{uid}, sort, c, has, n)
		if err != nil {
			serverError(w, r, err)
			return
		}
		s.favTotal(r, &p.Total, has, "fav_tracks", uid)
		writeJSON(w, 200, p)
		return
	}
	sql := `SELECT ` + trackCols + `, ft.created_at` + trackFrom + `JOIN fav_tracks ft ON ft.track_id = t.id WHERE ft.user_id = $1 `
	var rows pgx.Rows
	if has {
		rows, err = s.pool.Query(r.Context(), sql+`AND (ft.created_at, ft.track_id) < ($2, $3) ORDER BY ft.created_at DESC, ft.track_id DESC LIMIT $4`, uid, c.T, c.I, n+1)
	} else {
		rows, err = s.pool.Query(r.Context(), sql+`ORDER BY ft.created_at DESC, ft.track_id DESC LIMIT $2`, uid, n+1)
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, scanFavTrack)
	if err != nil {
		serverError(w, r, err)
		return
	}
	p := page(items, n, func(t Track) cursor { return cursor{T: t.favAt, I: t.ID} })
	if !has {
		var total int64
		if s.pool.QueryRow(r.Context(), `SELECT count(*) FROM fav_tracks WHERE user_id = $1`, uid).Scan(&total) == nil {
			p.Total = &total
		}
	}
	writeJSON(w, 200, p)
}

// favoriteArtists lists the favorite artists: last favorited first (sort=fav, the default), by
// name or by their newest release (sort=date).
func (s *Server) favoriteArtists(w http.ResponseWriter, r *http.Request) {
	c, has, err := readCursor(r)
	if err != nil {
		fail(w, 400, "bad cursor")
		return
	}
	uid := currentUser(r).ID
	n := limit(r, 200, 1000)
	args := []any{uid}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	sql := `SELECT a.id, a.name, NULL::text, a.release_count, a.latest_at, a.sort_name, fa.created_at FROM fav_artists fa
		JOIN artists a ON a.id = fa.artist_id WHERE fa.user_id = $1 `
	var key func(Entity) cursor
	switch listSort(r, "fav", "name", "date") {
	case "name":
		key = func(e Entity) cursor { return cursor{K: e.sortName, I: e.ID} }
		if has {
			sql += `AND (a.sort_name, a.id) > (` + arg(c.K) + `, ` + arg(c.I) + `) `
		}
		sql += `ORDER BY a.sort_name, a.id`
	case "date":
		key = func(e Entity) cursor { return cursor{T: e.Latest, I: e.ID} }
		if has {
			sql += `AND (a.latest_at, a.id) < (` + arg(c.T) + `, ` + arg(c.I) + `) `
		}
		sql += `ORDER BY a.latest_at DESC, a.id DESC`
	default:
		key = func(e Entity) cursor { return cursor{T: e.favAt, I: e.ID} }
		if has {
			sql += `AND (fa.created_at, fa.artist_id) < (` + arg(c.T) + `, ` + arg(c.I) + `) `
		}
		sql += `ORDER BY fa.created_at DESC, fa.artist_id DESC`
	}
	rows, err := s.pool.Query(r.Context(), sql+` LIMIT `+arg(n+1), args...)
	var items []Entity
	if err == nil {
		items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entity, error) {
			var e Entity
			err := row.Scan(&e.ID, &e.Name, &e.Code, &e.Releases, &e.Latest, &e.sortName, &e.favAt)
			return e, err
		})
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	p := page(items, n, key)
	s.favTotal(r, &p.Total, has, "fav_artists", uid)
	writeJSON(w, 200, p)
}

// favTotal sets the number of favorites on the first page.
func (s *Server) favTotal(r *http.Request, total **int64, has bool, table string, uid int64) {
	if has {
		return
	}
	var n int64
	if s.pool.QueryRow(r.Context(), `SELECT count(*) FROM `+table+` WHERE user_id = $1`, uid).Scan(&n) == nil {
		*total = &n
	}
}

// favTable: the favorites table of a kind, its id column and the table the ids point to.
func favTable(kind string) (table, col, target string, ok bool) {
	switch kind {
	case "folders":
		return "fav_folders", "folder_id", "folders", true
	case "tracks":
		return "fav_tracks", "track_id", "tracks", true
	case "artists":
		return "fav_artists", "artist_id", "artists", true
	}
	return "", "", "", false
}

func (s *Server) setFavorite(w http.ResponseWriter, r *http.Request) {
	table, col, target, ok := favTable(r.PathValue("kind"))
	id, idOK := pathID(r)
	if !ok || !idOK {
		fail(w, 400, "bad request")
		return
	}
	_, err := s.pool.Exec(r.Context(), `INSERT INTO `+table+` (user_id, `+col+`) SELECT $1, id FROM `+target+` WHERE id = $2
		ON CONFLICT DO NOTHING`, currentUser(r).ID, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"favorite": true})
}

func (s *Server) unsetFavorite(w http.ResponseWriter, r *http.Request) {
	table, col, _, ok := favTable(r.PathValue("kind"))
	id, idOK := pathID(r)
	if !ok || !idOK {
		fail(w, 400, "bad request")
		return
	}
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM `+table+` WHERE user_id = $1 AND `+col+` = $2`, currentUser(r).ID, id); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"favorite": false})
}
