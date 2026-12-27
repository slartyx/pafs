package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Listening history: the player reports a play once a track ran 30 s (or half of a short one).
// "Recently played" is per user; "most played" per user or for everybody, over 7/30 days or all.

func (s *Server) recordPlay(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		TrackID int64 `json:"trackId"`
	}
	if err := readJSON(r, &req); err != nil || req.TrackID <= 0 {
		fail(w, 400, "expected {trackId}")
		return
	}
	counted, err := s.insertPlay(r.Context(), u.ID, req.TrackID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 201, map[string]bool{"counted": counted})
}

// insertPlay records a play (also used by cast sessions, which count on the server). The chapters
// of an audiobook are not counted: they have a listening position, no history.
func (s *Server) insertPlay(ctx context.Context, userID, trackID int64) (bool, error) {
	// the same track again within a minute is one play (a reload, two tabs)
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO plays (user_id, track_id)
		SELECT $1, $2 WHERE EXISTS (SELECT 1 FROM tracks t JOIN folders f ON f.id = t.folder_id WHERE t.id = $2 AND `+musicOnly+`)
			AND NOT EXISTS (SELECT 1 FROM plays WHERE user_id = $1 AND track_id = $2 AND played_at > now() - interval '1 minute')`,
		userID, trackID)
	return tag.RowsAffected() == 1, err
}

// recentPlays: ?scope=me|all (default: me)
func (s *Server) recentPlays(w http.ResponseWriter, r *http.Request) {
	n := limit(r, 500, 500)
	var user any // nil = everybody
	if r.URL.Query().Get("scope") != "all" {
		user = currentUser(r).ID
	}
	// trackCols uses p for the parent (disc) folder, so the plays are pl here
	rows, err := s.pool.Query(r.Context(), `SELECT `+trackCols+`, pl.played_at, pl.user_id, coalesce(u.username, '')
		FROM plays pl JOIN tracks t ON t.id = pl.track_id
		JOIN folders f ON f.id = t.folder_id LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id
		LEFT JOIN users u ON u.id = pl.user_id
		WHERE ($1::bigint IS NULL OR pl.user_id = $1)
		ORDER BY pl.played_at DESC LIMIT $2`, user, n)
	if err != nil {
		serverError(w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Track, error) {
		var t Track
		var at time.Time
		var uid int64
		var uname string
		err := row.Scan(append(trackDest(&t), &at, &uid, &uname)...)
		t.PlayedAt = &at
		t.UserID = &uid
		if uname != "" {
			t.UserName = &uname
		}
		return t, err
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	if items == nil {
		items = []Track{}
	}
	writeJSON(w, 200, items)
}

func (s *Server) clearPlays(w http.ResponseWriter, r *http.Request) {
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM plays WHERE user_id = $1`, currentUser(r).ID); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// topPlays: ?scope=me|all &days=7|30|0 (0 = all time) &kind=tracks|releases
func (s *Server) topPlays(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n := limit(r, 50, 200)
	var user any // nil = everybody
	if q.Get("scope") != "all" {
		user = currentUser(r).ID
	}
	var since any
	switch q.Get("days") {
	case "", "0":
	case "7", "30", "365":
		var d int
		fmt.Sscan(q.Get("days"), &d)
		since = time.Now().AddDate(0, 0, -d)
	default:
		fail(w, 400, "days must be 7, 30, 365 or 0")
		return
	}
	const filter = `($1::bigint IS NULL OR p.user_id = $1) AND ($2::timestamptz IS NULL OR p.played_at > $2)`
	switch q.Get("kind") {
	case "releases":
		rows, err := s.pool.Query(r.Context(), `
			SELECT coalesce(par.id, f.id), count(*) FROM plays p JOIN tracks t ON t.id = p.track_id
			JOIN folders f ON f.id = t.folder_id LEFT JOIN folders par ON f.is_disc AND par.id = f.parent_id
			WHERE `+filter+` GROUP BY 1 ORDER BY 2 DESC, max(p.played_at) DESC LIMIT $3`, user, since, n)
		if err != nil {
			serverError(w, r, err)
			return
		}
		var ids []int64
		counts := map[int64]int64{}
		for rows.Next() {
			var id, c int64
			if err := rows.Scan(&id, &c); err != nil {
				rows.Close()
				serverError(w, r, err)
				return
			}
			ids, counts[id] = append(ids, id), c
		}
		if err := rows.Err(); err != nil {
			serverError(w, r, err)
			return
		}
		folders := []Folder{}
		if len(ids) > 0 {
			if folders, err = s.queryFolders(r.Context(), `WHERE f.id = ANY($1)`, ids); err != nil {
				serverError(w, r, err)
				return
			}
		}
		pos := map[int64]int{}
		for i, id := range ids {
			pos[id] = i
		}
		slices.SortFunc(folders, func(a, b Folder) int { return pos[a.ID] - pos[b.ID] })
		for i := range folders {
			c := counts[folders[i].ID]
			folders[i].Plays = &c
		}
		writeJSON(w, 200, folders)
	case "", "tracks":
		rows, err := s.pool.Query(r.Context(), `
			WITH c AS (SELECT p.track_id, count(*) AS n, max(p.played_at) AS last FROM plays p
				WHERE `+filter+` GROUP BY p.track_id ORDER BY n DESC, last DESC LIMIT $3)
			SELECT `+trackCols+`, c.n `+trackFrom+` JOIN c ON c.track_id = t.id ORDER BY c.n DESC, c.last DESC`, user, since, n)
		if err != nil {
			serverError(w, r, err)
			return
		}
		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Track, error) {
			var t Track
			var c int64
			err := row.Scan(append(trackDest(&t), &c)...)
			t.Plays = &c
			return t, err
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			serverError(w, r, err)
			return
		}
		if items == nil {
			items = []Track{}
		}
		writeJSON(w, 200, items)
	default:
		fail(w, 400, "kind must be tracks or releases")
	}
}
