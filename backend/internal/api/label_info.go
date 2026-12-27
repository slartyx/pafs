package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/cover"
)

// Facts and logo of a label for label folders and label pages: asked online the first time the
// label is shown (no share access), kept in label_info and asked again after a while, like the
// facts of a release. The logo is downloaded once and kept as a square JPEG in the cover cache.

// labelDirLabel: the label of a label folder f (first level of a library with label folders), that
// is the label of its releases.
const labelDirLabel = `(SELECT c.label_id FROM folders c WHERE c.parent_id = f.id AND c.is_release AND c.label_id IS NOT NULL LIMIT 1)`

var errNoLabel = errors.New("label not found")

// labelRetryTTL: a label whose sources could not be asked (MusicBrainz busy) is asked again after this
const labelRetryTTL = time.Hour

// labelFacts (GET /api/labels/{id}/info): the facts of a label; {} when nothing is known (or the
// facts are off).
func (s *Server) labelFacts(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	if !s.cfg.InfoOnline {
		writeJSON(w, 200, map[string]any{})
		return
	}
	data, _, err := s.labelInfo(r.Context(), id)
	switch {
	case errors.Is(err, errNoLabel):
		fail(w, 404, "label not found")
	case r.Context().Err() != nil:
		// gone: the lookup goes on and is stored for the next request
	case err != nil:
		serverError(w, r, err)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	}
}

// labelInfo returns the stored facts of a label and its logo URL, or looks them up when there are
// none yet. Old facts are returned at once and looked up again in the background: a lookup takes
// up to a minute and a half when MusicBrainz is busy, the logo of a grid tile must not wait for it.
func (s *Server) labelInfo(ctx context.Context, id int64) ([]byte, string, error) {
	var data []byte
	var logo string
	var good bool
	var at time.Time
	err := s.pool.QueryRow(ctx, `SELECT info, logo, ok, fetched_at FROM label_info WHERE label_id = $1`, id).Scan(&data, &logo, &good, &at)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, "", err
	}
	if err == nil && (good && time.Since(at) < infoTTL || !good && time.Since(at) < labelRetryTTL) {
		return data, logo, nil
	}
	c := s.labelInfos.lookup(id, s.loadLabelInfo)
	if err == nil {
		return data, logo, nil // old: shown now, the lookup is stored for the next request
	}
	select {
	case <-c.done:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	return c.data, c.tag, c.err
}

// loadLabelInfo asks the sources for a label and stores the answer (data: the facts, tag: the logo
// URL). A failed lookup keeps what an earlier one found.
func (s *Server) loadLabelInfo(id int64) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var name, code string
	if err := s.pool.QueryRow(ctx, `SELECT name, coalesce(code, '') FROM labels WHERE id = $1`, id).Scan(&name, &code); errors.Is(err, pgx.ErrNoRows) {
		return nil, "", errNoLabel
	} else if err != nil {
		return nil, "", err
	}
	rows, err := s.pool.Query(ctx, `SELECT catno FROM folders WHERE label_id = $1 AND is_release AND coalesce(catno, '') <> ''
		ORDER BY dir_mtime DESC LIMIT 3`, id)
	if err != nil {
		return nil, "", err
	}
	catnos, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, "", err
	}
	// a failed lookup may still bring what Discogs knows: shown until the next try (an hour later),
	// but it never replaces the facts of a lookup that went through
	info, err := s.online.Label(ctx, cover.LabelQuery{Name: name, Code: code, Catnos: catnos})
	good := err == nil
	if err != nil {
		slog.Info("label info lookup failed, tried again in an hour", "label", id, "err", err, "discogs", info != nil)
	}
	data, logo := []byte("{}"), ""
	if info != nil {
		if data, err = json.Marshal(info); err != nil {
			return nil, "", err
		}
		logo = info.Logo
	}
	err = s.pool.QueryRow(ctx, `INSERT INTO label_info (label_id, info, logo, ok, fetched_at) VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (label_id) DO UPDATE SET ok = EXCLUDED.ok, fetched_at = now(),
			info = CASE WHEN EXCLUDED.ok OR NOT label_info.ok AND EXCLUDED.info <> '{}' THEN EXCLUDED.info ELSE label_info.info END,
			logo = CASE WHEN EXCLUDED.ok OR NOT label_info.ok AND EXCLUDED.info <> '{}' THEN EXCLUDED.logo ELSE label_info.logo END
		RETURNING info, logo`, id, data, logo, good).Scan(&data, &logo)
	if err != nil {
		return nil, "", err
	}
	return data, logo, nil
}

// labelLogo (GET /api/labels/{id}/logo): the logo of a label.
func (s *Server) labelLogo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	s.serveLabelLogo(w, r, id)
}

// serveLabelLogo serves the logo of a label as a square JPEG (s=thumb: the small copy of the cover
// grid), 404 when it has none.
func (s *Server) serveLabelLogo(w http.ResponseWriter, r *http.Request, id int64) {
	if !s.cfg.InfoOnline {
		fail(w, 404, "no logo")
		return
	}
	c := s.labelLogos.lookup(id, s.loadLabelLogo)
	select {
	case <-c.done:
	case <-r.Context().Done():
		return // the lookup goes on and is cached for the next request
	}
	switch {
	case errors.Is(c.err, cover.ErrOnline):
		w.Header().Set("Retry-After", "600")
		fail(w, http.StatusServiceUnavailable, "logo not available right now")
	case c.err != nil:
		serverError(w, r, c.err)
	case c.data == nil:
		fail(w, 404, "no logo")
	default:
		data, tag := c.data, c.tag
		if r.URL.Query().Get("s") == "thumb" {
			var err error
			if data, tag, err = s.thumbAt(s.labelLogoPath(id, tag, "t"), c.data, tag); err != nil {
				serverError(w, r, err)
				return
			}
		}
		h := w.Header()
		h.Set("Content-Type", "image/jpeg")
		h.Set("Cache-Control", "private, no-cache")
		h.Set("ETag", tag)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}
}

func (s *Server) labelLogoPath(id int64, tag, suffix string) string {
	return filepath.Join(s.cfg.CacheDir, "labels", fmt.Sprintf("%d-%s%s.jpg", id, trimQuotes(tag), suffix))
}

// loadLabelLogo returns the logo of a label from the cache, or downloads it (after the facts
// named it). A logo that is gone or no image is forgotten.
func (s *Server) loadLabelLogo(id int64) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, logo, err := s.labelInfo(ctx, id)
	if errors.Is(err, errNoLabel) || err == nil && logo == "" {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	tag := `"` + etagOf(logo) + `"`
	p := s.labelLogoPath(id, tag, "")
	if b, err := os.ReadFile(p); err == nil {
		return b, tag, nil
	}
	raw, err := s.online.Logo(ctx, logo)
	if err != nil {
		return nil, "", err
	}
	var tile []byte
	if raw != nil {
		tile, err = cover.LogoTile(raw)
	}
	if raw == nil || err != nil {
		slog.Debug("label logo not usable", "label", id, "url", logo, "err", err)
		_, err := s.pool.Exec(ctx, `UPDATE label_info SET logo = '' WHERE label_id = $1 AND logo = $2`, id, logo)
		return nil, "", err
	}
	s.writeCache(p, tile)
	return tile, tag, nil
}
