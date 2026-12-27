package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"plainaudiofs/internal/normalize"
)

// The wanted list: what a user is missing (from a list import, or typed in). Open entries are
// checked against the collection whenever the list or its count is asked for, so a release that
// arrives with a scan shows up as found without anything to start.

const maxWanted = 2000

type WantedItem struct {
	ID        int64      `json:"id"`
	Artist    string     `json:"artist"`
	Title     string     `json:"title"`
	Source    *string    `json:"source"`
	CreatedAt time.Time  `json:"createdAt"`
	FoundAt   *time.Time `json:"foundAt"`
	New       bool       `json:"new"` // found and not seen yet
	Playlist  *int64     `json:"playlistId"`
	Release   *Folder    `json:"release,omitempty"`
	Track     *Track     `json:"track,omitempty"`
	folderID  *int64
	trackID   *int64
}

func wantedKey(artist, title string) string {
	return normalize.SameKey(artist) + "|" + alnum(title)
}

// checkWanted looks for the user's open entries in the collection and marks those found.
func (s *Server) checkWanted(ctx context.Context, uid int64) error {
	s.quickMu.Lock()
	if s.wantedChecked == nil {
		s.wantedChecked = map[int64]time.Time{}
	}
	s.wantedChecked[uid] = time.Now()
	s.quickMu.Unlock()
	rows, err := s.pool.Query(ctx, `SELECT id, artist, title FROM wanted
		WHERE user_id = $1 AND found_folder_id IS NULL AND found_track_id IS NULL`, uid)
	if err != nil {
		return err
	}
	var ids []int64
	var entries []listEntry
	for rows.Next() {
		var id int64
		var e listEntry
		if err := rows.Scan(&id, &e.Artist, &e.Title); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
		entries = append(entries, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(entries) == 0 {
		return err
	}
	relOf, trackOf, err := s.matchEntries(ctx, entries)
	if err != nil {
		return err
	}
	var fid, frel, ftrack []int64
	for i, id := range ids {
		if relOf[i] != 0 || trackOf[i] != 0 {
			fid, frel, ftrack = append(fid, id), append(frel, relOf[i]), append(ftrack, trackOf[i])
		}
	}
	if len(fid) > 0 {
		_, err = s.pool.Exec(ctx, `UPDATE wanted w SET found_folder_id = nullif(q.rel, 0), found_track_id = nullif(q.track, 0),
			found_at = now(), seen = false
			FROM unnest($2::bigint[], $3::bigint[], $4::bigint[]) AS q(id, rel, track)
			WHERE w.id = q.id AND w.user_id = $1`, uid, fid, frel, ftrack)
	}
	return err
}

// listWanted: GET /api/wanted[?playlist=id] – found entries first (newest find first), then the
// open ones; the found ones listed count as seen afterwards.
func (s *Server) listWanted(w http.ResponseWriter, r *http.Request) {
	uid := currentUser(r).ID
	ctx := r.Context()
	var playlist *int64
	if v := r.URL.Query().Get("playlist"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			fail(w, 400, "bad playlist")
			return
		}
		playlist = &id
	}
	if err := s.checkWanted(ctx, uid); err != nil {
		serverError(w, r, err)
		return
	}
	rows, err := s.pool.Query(ctx, `SELECT id, artist, title, source, created_at,
			CASE WHEN found_folder_id IS NULL AND found_track_id IS NULL THEN NULL ELSE found_at END,
			NOT seen AND (found_folder_id IS NOT NULL OR found_track_id IS NOT NULL), found_folder_id, found_track_id, playlist_id
		FROM wanted WHERE user_id = $1 AND ($3::bigint IS NULL OR playlist_id = $3)
		ORDER BY (found_folder_id IS NULL AND found_track_id IS NULL), found_at DESC NULLS LAST, created_at DESC, id DESC
		LIMIT $2`, uid, maxWanted, playlist)
	if err != nil {
		serverError(w, r, err)
		return
	}
	items := []WantedItem{}
	var folderIDs, trackIDs []int64
	for rows.Next() {
		var it WantedItem
		if err := rows.Scan(&it.ID, &it.Artist, &it.Title, &it.Source, &it.CreatedAt, &it.FoundAt, &it.New, &it.folderID, &it.trackID, &it.Playlist); err != nil {
			rows.Close()
			serverError(w, r, err)
			return
		}
		if it.folderID != nil {
			folderIDs = append(folderIDs, *it.folderID)
		} else if it.trackID != nil {
			trackIDs = append(trackIDs, *it.trackID)
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	folders := map[int64]Folder{}
	if len(folderIDs) > 0 {
		fs, err := s.queryFolders(ctx, `WHERE f.id = ANY($1)`, folderIDs)
		if err != nil {
			serverError(w, r, err)
			return
		}
		for _, f := range fs {
			folders[f.ID] = f
		}
	}
	tracks := map[int64]Track{}
	if len(trackIDs) > 0 {
		ts, err := s.queryTracks(ctx, `WHERE t.id = ANY($1)`, trackIDs)
		if err != nil {
			serverError(w, r, err)
			return
		}
		for _, t := range ts {
			tracks[t.ID] = t
		}
	}
	for i := range items {
		if id := items[i].folderID; id != nil {
			if f, ok := folders[*id]; ok {
				items[i].Release = &f
			}
		} else if id := items[i].trackID; id != nil {
			if t, ok := tracks[*id]; ok {
				items[i].Track = &t
			}
		}
	}
	if _, err := s.pool.Exec(ctx, `UPDATE wanted SET seen = true WHERE user_id = $1 AND NOT seen
		AND (found_folder_id IS NOT NULL OR found_track_id IS NOT NULL)
		AND ($2::bigint IS NULL OR playlist_id = $2)`, uid, playlist); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// wantedCount: GET /api/wanted/count – {open, found, new} for the sidebar.
func (s *Server) wantedCount(w http.ResponseWriter, r *http.Request) {
	uid := currentUser(r).ID
	// the badge: compared with the collection at most every 5 minutes (it takes 2 s with a large
	// collection, and every start of the web UI asks); the list itself always compares
	s.quickMu.Lock()
	due := time.Since(s.wantedChecked[uid]) >= 5*time.Minute
	s.quickMu.Unlock()
	if due {
		if err := s.checkWanted(r.Context(), uid); err != nil {
			serverError(w, r, err)
			return
		}
	}
	var open, found, fresh int
	err := s.pool.QueryRow(r.Context(), `SELECT
		count(*) FILTER (WHERE found_folder_id IS NULL AND found_track_id IS NULL),
		count(*) FILTER (WHERE found_folder_id IS NOT NULL OR found_track_id IS NOT NULL),
		count(*) FILTER (WHERE NOT seen AND (found_folder_id IS NOT NULL OR found_track_id IS NOT NULL))
		FROM wanted WHERE user_id = $1`, uid).Scan(&open, &found, &fresh)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"open": open, "found": found, "new": fresh})
}

// addWanted: POST /api/wanted {items: [{artist, title}], source?, playlistId?} – entries already
// on the list are kept; one without a playlist joins the given one.
func (s *Server) addWanted(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []struct {
			Artist string `json:"artist"`
			Title  string `json:"title"`
		} `json:"items"`
		Source   string `json:"source"`
		Playlist *int64 `json:"playlistId"`
	}
	if err := readJSON(r, &req); err != nil || len(req.Items) == 0 || len(req.Items) > maxWanted {
		fail(w, 400, "expected {items: [{artist, title}], source?}")
		return
	}
	var artists, titles, keys []string
	seen := map[string]bool{}
	for _, it := range req.Items {
		a, t := strings.TrimSpace(it.Artist), strings.TrimSpace(it.Title)
		k := wantedKey(a, t)
		if a == "" || t == "" || utf8.RuneCountInString(a) > 200 || utf8.RuneCountInString(t) > 300 || seen[k] {
			continue
		}
		seen[k] = true
		artists, titles, keys = append(artists, a), append(titles, t), append(keys, k)
	}
	if len(keys) == 0 {
		fail(w, 400, "no artist and title given")
		return
	}
	var source *string
	if src := strings.TrimSpace(req.Source); src != "" && utf8.RuneCountInString(src) <= 200 {
		source = &src
	}
	uid := currentUser(r).ID
	if req.Playlist != nil {
		var ok bool
		if err := s.pool.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM playlists WHERE id = $1 AND user_id = $2)`,
			*req.Playlist, uid).Scan(&ok); err != nil {
			serverError(w, r, err)
			return
		}
		if !ok {
			fail(w, 404, "no such playlist")
			return
		}
	}
	var count int
	if err := s.pool.QueryRow(r.Context(), `SELECT count(*) FROM wanted WHERE user_id = $1`, uid).Scan(&count); err != nil {
		serverError(w, r, err)
		return
	}
	if count+len(keys) > maxWanted {
		fail(w, 400, "the wanted list holds at most 2000 entries")
		return
	}
	// xmax = 0: the row was inserted, not an existing one linked to the playlist
	rows, err := s.pool.Query(r.Context(), `INSERT INTO wanted (user_id, artist, title, entry_key, source, playlist_id)
		SELECT $1, a, t, k, $5, $6 FROM unnest($2::text[], $3::text[], $4::text[]) AS q(a, t, k)
		ON CONFLICT (user_id, entry_key) DO UPDATE SET playlist_id = EXCLUDED.playlist_id
			WHERE wanted.playlist_id IS NULL AND EXCLUDED.playlist_id IS NOT NULL
		RETURNING xmax = 0`, uid, artists, titles, keys, source, req.Playlist)
	if err != nil {
		serverError(w, r, err)
		return
	}
	s.quickMu.Lock()
	delete(s.wantedChecked, uid) // new entries: the next count compares them at once
	s.quickMu.Unlock()
	added := 0
	for rows.Next() {
		var inserted bool
		if err := rows.Scan(&inserted); err != nil {
			rows.Close()
			serverError(w, r, err)
			return
		}
		if inserted {
			added++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"added": added})
}

// deleteWanted: DELETE /api/wanted/{id}.
func (s *Server) deleteWanted(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	tag, err := s.pool.Exec(r.Context(), `DELETE FROM wanted WHERE id = $1 AND user_id = $2`, id, currentUser(r).ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		fail(w, 404, "not on the wanted list")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// clearFound: DELETE /api/wanted/found removes the found entries.
func (s *Server) clearFound(w http.ResponseWriter, r *http.Request) {
	tag, err := s.pool.Exec(r.Context(), `DELETE FROM wanted WHERE user_id = $1
		AND (found_folder_id IS NOT NULL OR found_track_id IS NOT NULL)`, currentUser(r).ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"removed": tag.RowsAffected()})
}
