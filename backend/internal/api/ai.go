package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/embed"
)

// AI music search on CLAP vectors (pgvector): free text -> tracks and releases, and "sounds
// like" for a track or a folder. Only tracks the indexer has analysed take part.

type aiResult struct {
	Tracks   []Track  `json:"tracks"`
	Releases []Folder `json:"releases"`
	Missing  bool     `json:"missing,omitempty"` // the reference has no vector (not analysed yet)
}

type hit struct {
	track, release int64
	libID          int64
	path           string
	score          float64
}

func (s *Server) aiOff(w http.ResponseWriter) bool {
	if s.emb == nil {
		fail(w, http.StatusServiceUnavailable, "AI search is off (EMBED_URL not set)")
		return true
	}
	return false
}

func (s *Server) aiStatus(w http.ResponseWriter, r *http.Request) {
	res := map[string]any{"enabled": s.emb != nil}
	if s.emb != nil {
		c, err := s.aiCoverageNow(r.Context())
		if err != nil {
			serverError(w, r, err)
			return
		}
		res["model"] = embed.Model
		res["analyzed"], res["total"], res["failed"] = c[0], c[1], c[2]
	}
	writeJSON(w, 200, res)
}

// aiCoverageNow: how many tracks are analysed, counted at most once a minute (the count runs over
// all tracks and takes a second or more; every start of the web UI asks for it).
func (s *Server) aiCoverageNow(ctx context.Context) ([3]int64, error) {
	s.quickMu.Lock()
	c, at := s.aiCoverage, s.aiCoverageAt
	s.quickMu.Unlock()
	if time.Since(at) < time.Minute {
		return c, nil
	}
	done, total, failed, err := embed.Coverage(ctx, s.pool)
	if err != nil {
		return c, err
	}
	c = [3]int64{done, total, failed}
	s.quickMu.Lock()
	s.aiCoverage, s.aiCoverageAt = c, time.Now()
	s.quickMu.Unlock()
	return c, nil
}

// nearest returns the k tracks closest to vec (a pgvector literal or a $-expression result).
func (s *Server) nearest(ctx context.Context, vec string, k int) ([]hit, error) {
	var hits []hit
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// HNSW looks at ef_search candidates; it must be at least k to return k rows
		if _, err := tx.Exec(ctx, `SELECT set_config('hnsw.ef_search', $1, true)`, "400"); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT n.track_id, coalesce(p.id, f.id), f.library_id, coalesce(p.path, f.path), 1 - n.d
			FROM (SELECT track_id, v <=> $1::vector AS d FROM emb_clap ORDER BY v <=> $1::vector LIMIT $2) n
			JOIN tracks t ON t.id = n.track_id
			JOIN folders f ON f.id = t.folder_id
			LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id
			WHERE `+musicOnly+` -- vectors of a library that became an audiobook library since
			ORDER BY n.d`, vec, k)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h hit
			if err := rows.Scan(&h.track, &h.release, &h.libID, &h.path, &h.score); err != nil {
				return err
			}
			hits = append(hits, h)
		}
		return rows.Err()
	})
	return hits, err
}

// collect turns hits into the response: the best nTracks tracks and the releases ordered by
// their best track. skip leaves out hits (e.g. the reference release itself).
func (s *Server) collect(ctx context.Context, hits []hit, nTracks, nReleases int, skip func(hit) bool) (aiResult, error) {
	res := aiResult{Tracks: []Track{}, Releases: []Folder{}}
	var trackIDs, relIDs []int64
	score := map[int64]float64{}
	seenRel := map[int64]bool{}
	perRelease := map[int64]int{}
	for _, h := range hits {
		if skip != nil && skip(h) {
			continue
		}
		// at most 3 tracks of one release, so one album does not fill the whole list
		if len(trackIDs) < nTracks && perRelease[h.release] < 3 {
			trackIDs = append(trackIDs, h.track)
			score[h.track] = h.score
			perRelease[h.release]++
		}
		if !seenRel[h.release] && len(relIDs) < nReleases {
			seenRel[h.release] = true
			relIDs = append(relIDs, h.release)
		}
	}
	if len(trackIDs) > 0 {
		tracks, err := s.queryTracks(ctx, `WHERE t.id = ANY($1)`, trackIDs)
		if err != nil {
			return res, err
		}
		pos := map[int64]int{}
		for i, id := range trackIDs {
			pos[id] = i
		}
		slices.SortFunc(tracks, func(a, b Track) int { return pos[a.ID] - pos[b.ID] })
		for i := range tracks {
			sc := score[tracks[i].ID]
			tracks[i].Score = &sc
		}
		res.Tracks = tracks
	}
	if len(relIDs) > 0 {
		rels, err := s.queryFolders(ctx, `WHERE f.id = ANY($1)`, relIDs)
		if err != nil {
			return res, err
		}
		pos := map[int64]int{}
		for i, id := range relIDs {
			pos[id] = i
		}
		slices.SortFunc(rels, func(a, b Folder) int { return pos[a.ID] - pos[b.ID] })
		res.Releases = rels
	}
	return res, nil
}

func (s *Server) semanticSearch(w http.ResponseWriter, r *http.Request) {
	if s.aiOff(w) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || utf8.RuneCountInString(q) > 300 {
		fail(w, 400, "expected q (1-300 characters)")
		return
	}
	vec, err := s.emb.Text(r.Context(), q)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	hits, err := s.nearest(r.Context(), embed.Literal(vec), 400)
	if err != nil {
		serverError(w, r, err)
		return
	}
	res, err := s.collect(r.Context(), hits, limit(r, 60, 200), 40, nil)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) similarTrack(w http.ResponseWriter, r *http.Request) {
	if s.aiOff(w) {
		return
	}
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	var vec string
	var rel int64
	err := s.pool.QueryRow(r.Context(), `
		SELECT e.v::text, coalesce(p.id, f.id) FROM emb_clap e
		JOIN tracks t ON t.id = e.track_id JOIN folders f ON f.id = t.folder_id
		LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id
		WHERE e.track_id = $1`, id).Scan(&vec, &rel)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 200, aiResult{Tracks: []Track{}, Releases: []Folder{}, Missing: true})
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	hits, err := s.nearest(r.Context(), vec, 400)
	if err != nil {
		serverError(w, r, err)
		return
	}
	// other tracks of the same release are trivially similar: leave them out
	res, err := s.collect(r.Context(), hits, limit(r, 50, 200), 30, func(h hit) bool { return h.release == rel })
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

// similarFolder: the average sound of everything in a folder (a release, or a whole label
// folder) against the rest of the collection.
func (s *Server) similarFolder(w http.ResponseWriter, r *http.Request) {
	if s.aiOff(w) {
		return
	}
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	var libID int64
	var path string
	if err := s.pool.QueryRow(r.Context(), `SELECT library_id, path FROM folders WHERE id = $1`, id).Scan(&libID, &path); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			fail(w, 404, "folder not found")
			return
		}
		serverError(w, r, err)
		return
	}
	prefix := escapeLike(path) + "/%"
	var vec *string
	err := s.pool.QueryRow(r.Context(), `
		SELECT avg(e.v)::text FROM emb_clap e JOIN tracks t ON t.id = e.track_id JOIN folders f ON f.id = t.folder_id
		WHERE f.library_id = $1 AND (f.id = $2 OR ($3 <> '' AND f.path LIKE $4) OR $3 = '')`, libID, id, path, prefix).Scan(&vec)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if vec == nil {
		writeJSON(w, 200, aiResult{Tracks: []Track{}, Releases: []Folder{}, Missing: true})
		return
	}
	hits, err := s.nearest(r.Context(), *vec, 600)
	if err != nil {
		serverError(w, r, err)
		return
	}
	inside := func(h hit) bool {
		return h.libID == libID && (path == "" || h.path == path || strings.HasPrefix(h.path, path+"/"))
	}
	res, err := s.collect(r.Context(), hits, limit(r, 50, 200), 40, inside)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
