package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Facts about artist and album for the release view: asked online the first time a release is
// shown (no share access), kept in release_info and asked again after a while.

const (
	infoTTL      = 30 * 24 * time.Hour
	infoRetryTTL = 24 * time.Hour // after a failed lookup
)

// releaseInfo (GET /api/folders/{id}/info): {album?, artist?}; {} when nothing is known (or the
// facts are off).
func (s *Server) releaseInfo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	id, ok, err := s.releaseOf(r.Context(), id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !ok {
		fail(w, 404, "release not found")
		return
	}
	if !s.cfg.InfoOnline {
		writeJSON(w, 200, map[string]any{})
		return
	}
	var cached []byte
	var good bool
	var at time.Time
	err = s.pool.QueryRow(r.Context(), `SELECT info, ok, fetched_at FROM release_info WHERE folder_id = $1`, id).Scan(&cached, &good, &at)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		serverError(w, r, err)
		return
	}
	fresh := err == nil && (good && time.Since(at) < infoTTL || !good && time.Since(at) < infoRetryTTL)
	if !fresh {
		c := s.infos.lookup(id, s.loadInfo)
		if err != nil { // nothing stored yet: wait for the lookup
			select {
			case <-c.done:
			case <-r.Context().Done():
				return // the lookup goes on and is stored for the next request
			}
			if c.err != nil {
				serverError(w, r, c.err)
				return
			}
			cached = c.data
		}
		// else: old facts are shown now and looked up again in the background (a lookup takes up to a
		// minute and a half when MusicBrainz is busy)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(cached)
}

// loadInfo asks the sources for a release and stores the answer.
func (s *Server) loadInfo(id int64) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	q, err := s.coverQuery(ctx, id)
	if err != nil {
		return nil, "", err
	}
	var choice *string
	if err := s.pool.QueryRow(ctx, `SELECT cover FROM folders WHERE id = $1`, id).Scan(&choice); err != nil {
		return nil, "", err
	}
	ref := "" // a cover from MusicBrainz names the release already
	if choice != nil && strings.HasPrefix(*choice, "web:") {
		ref = strings.TrimPrefix(*choice, "web:")
	}
	info, err := s.online.Info(ctx, q, ref, q.Artist == "")
	good := err == nil
	if err != nil {
		slog.Debug("release info lookup failed", "folder", id, "err", err)
	}
	var data []byte
	if info == nil {
		data = []byte("{}")
	} else if data, err = json.Marshal(info); err != nil {
		return nil, "", err
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO release_info (folder_id, info, ok, fetched_at) VALUES ($1, $2, $3, now())
		ON CONFLICT (folder_id) DO UPDATE SET info = EXCLUDED.info, ok = EXCLUDED.ok, fetched_at = now()`, id, data, good); err != nil {
		return nil, "", err
	}
	return data, "", nil
}
