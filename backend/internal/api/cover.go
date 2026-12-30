package api

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"go.senan.xyz/taglib"

	"plainaudiofs/internal/cover"
	"plainaudiofs/internal/scanner"
)

// Covers are looked up the first time a release is shown, not by the scan: one directory listing
// and one image read on the share, then the scaled JPEG lives in the local cache and the share is
// not touched again for it. folders.cover remembers the choice (see migration 0013).

var errShareOffline = errors.New("share not reachable")

type coverCall struct {
	done chan struct{}
	data []byte // nil: release has no cover
	tag  string // ETag
	err  error
}

type covers struct {
	mu       sync.Mutex
	inflight map[int64]*coverCall // one lookup per release at a time
	share    chan struct{}        // at most two lookups read from the shares at once
	failed   map[int64]time.Time  // releases whose online search failed (busy, network): when
}

func newCovers() *covers {
	return &covers{inflight: map[int64]*coverCall{}, share: make(chan struct{}, 2), failed: map[int64]time.Time{}}
}

// onlineRetry: how long a release whose online cover search failed is not searched again. Without
// it every view of such a release waited for another search (half a minute and more while
// MusicBrainz is busy); 6,500 releases have no cover on the share.
const onlineRetry = time.Hour

// onlineDue: the online search for a release may run (it did not fail within onlineRetry).
func (c *covers) onlineDue(id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.failed[id]
	if ok && time.Since(at) >= onlineRetry {
		delete(c.failed, id)
		ok = false
	}
	return !ok
}

func (c *covers) onlineFailed(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failed[id] = time.Now()
}

// releaseCover serves the cover of a release (a disc folder shows its release's cover, a label
// folder the logo of its label) as JPEG, 404 when it has none.
func (s *Server) releaseCover(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	var isRelease, isDisc bool
	var parent, label *int64
	var choice *string // folders.cover of the release
	err := s.pool.QueryRow(r.Context(), `SELECT f.is_release, f.is_disc, f.parent_id, CASE WHEN lb.label_dirs AND f.depth = 1 THEN `+labelDirLabel+` END,
			CASE WHEN f.is_disc THEN (SELECT p.cover FROM folders p WHERE p.id = f.parent_id) ELSE f.cover END
		FROM folders f JOIN libraries lb ON lb.id = f.library_id WHERE f.id = $1`, id).Scan(&isRelease, &isDisc, &parent, &label, &choice)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "folder not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	if isDisc && parent != nil {
		id, isRelease = *parent, true
	}
	if !isRelease && label != nil { // a label folder shows the logo of its label
		s.serveLabelLogo(w, r, *label)
		return
	}
	if !isRelease {
		fail(w, 404, "no cover")
		return
	}
	if choice != nil && *choice != "" && *choice != "none" && s.serveCachedCover(w, r, id, *choice) {
		return
	}

	c := s.covers.lookup(id, s.loadCover)
	select {
	case <-c.done:
	case <-r.Context().Done():
		return // the lookup goes on and is cached for the next request
	}
	switch {
	case errors.Is(c.err, errShareOffline):
		w.Header().Set("Retry-After", "60")
		fail(w, http.StatusServiceUnavailable, "cover not available right now (share offline?)")
	case c.err != nil:
		serverError(w, r, c.err)
	case c.data == nil:
		fail(w, 404, "no cover") // not cached by browsers: a later online search may find one
	default:
		data, tag := c.data, c.tag
		if r.URL.Query().Get("s") == "thumb" { // the grid: a small copy, made once from the cached cover
			var err error
			if data, tag, err = s.thumbOf(id, c.data, c.tag); err != nil {
				serverError(w, r, err)
				return
			}
		}
		h := w.Header()
		h.Set("Content-Type", "image/jpeg")
		// asked again every time (a 304 while unchanged): a cover an admin changed shows at once
		// everywhere, not after a day in the browser cache
		h.Set("Cache-Control", "private, no-cache")
		h.Set("ETag", tag)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}
}

// serveCachedCover answers a cover request from the cache when the cover is known: a 304 when the
// browser has it (no file read at all: the grid asks again for every tile on every visit), else the
// cached file (the thumbnail for s=thumb). false: not in the cache, the lookup makes it.
func (s *Server) serveCachedCover(w http.ResponseWriter, r *http.Request, id int64, choice string) bool {
	tag := `"` + etagOf(choice) + `"`
	p := s.coverPath(id, choice)
	if r.URL.Query().Get("s") == "thumb" {
		p, tag = s.thumbPath(id, tag), `"`+etagOf(choice)+`t"`
	}
	h := w.Header()
	if etagMatches(r.Header.Get("If-None-Match"), tag) {
		h.Set("Cache-Control", "private, no-cache")
		h.Set("ETag", tag)
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", tag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
	return true
}

// etagMatches: the If-None-Match header names the tag.
func etagMatches(header, tag string) bool {
	for _, t := range strings.Split(header, ",") {
		if t = strings.TrimPrefix(strings.TrimSpace(t), "W/"); t == tag || t == "*" {
			return true
		}
	}
	return false
}

// thumbOf returns the thumbnail of a cover, from the cache or scaled now.
func (s *Server) thumbOf(id int64, img []byte, tag string) ([]byte, string, error) {
	return s.thumbAt(s.thumbPath(id, tag), img, tag)
}

func (s *Server) thumbPath(id int64, tag string) string {
	return filepath.Join(s.cfg.CacheDir, "covers", fmt.Sprintf("%d-%st.jpg", id, trimQuotes(tag)))
}

func trimQuotes(tag string) string { return strings.Trim(tag, `"`) }

// thumbAt returns the thumbnail of an image kept in cache file p, or scales it now.
func (s *Server) thumbAt(p string, img []byte, tag string) ([]byte, string, error) {
	tt := `"` + trimQuotes(tag) + `t"`
	if b, err := os.ReadFile(p); err == nil {
		return b, tt, nil
	}
	b, err := cover.ScaleTo(img, cover.ThumbSide)
	if err != nil {
		return nil, "", err
	}
	s.writeCache(p, b)
	return b, tt, nil
}

func (s *Server) writeCache(p string, data []byte) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
		tmp := p + ".tmp"
		if err = os.WriteFile(tmp, data, 0o644); err == nil {
			err = os.Rename(tmp, p)
		}
		if err != nil {
			slog.Warn("cover cache not writable", "dir", s.cfg.CacheDir, "err", err)
		}
	}
}

// lookup runs load once per release; concurrent requests for the same release share the result.
func (c *covers) lookup(id int64, load func(int64) ([]byte, string, error)) *coverCall {
	c.mu.Lock()
	if call, ok := c.inflight[id]; ok {
		c.mu.Unlock()
		return call
	}
	call := &coverCall{done: make(chan struct{})}
	c.inflight[id] = call
	c.mu.Unlock()
	go func() {
		defer func() {
			if v := recover(); v != nil { // a decoder or tag reader tripped over a broken file
				slog.Error("panic", "in", "lookup", "id", id, "panic", v)
				call.data, call.tag, call.err = nil, "", errors.New("lookup failed")
			}
			c.mu.Lock()
			delete(c.inflight, id)
			c.mu.Unlock()
			close(call.done)
		}()
		call.data, call.tag, call.err = load(id)
	}()
	return call
}

func etagOf(choice string) string {
	h := fnv.New64a()
	io.WriteString(h, choice)
	return fmt.Sprintf("%016x", h.Sum64())
}

func (s *Server) coverPath(id int64, choice string) string {
	return filepath.Join(s.cfg.CacheDir, "covers", fmt.Sprintf("%d-%s.jpg", id, etagOf(choice)))
}

// loadCover returns the scaled cover from the cache, or finds and scales it: first in the release
// dir and its tracks on the share, then (when enabled) online. What was found is remembered in
// folders.cover: "file:…", "tag:…" or "web:<source ref>" (a cover, cached locally), "" (nothing on
// the share; the online search is still open), "none" (nothing anywhere: not asked again).
func (s *Server) loadCover(id int64) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*s.ioTimeout())
	defer cancel()
	var choice *string
	if err := s.pool.QueryRow(ctx, `SELECT cover FROM folders WHERE id = $1`, id).Scan(&choice); err != nil {
		return nil, "", err
	}
	state := ""
	if choice != nil {
		state = *choice
	}
	if state == "none" {
		return nil, "", nil
	}
	if state != "" {
		if b, err := os.ReadFile(s.coverPath(id, state)); err == nil {
			return b, `"` + etagOf(state) + `"`, nil
		}
		if strings.HasPrefix(state, "upload:") { // added by hand: kept in the database
			var b []byte
			if err := s.pool.QueryRow(ctx, `SELECT data FROM cover_uploads WHERE folder_id = $1`, id).Scan(&b); err == nil {
				s.writeCache(s.coverPath(id, state), b)
				return b, `"` + etagOf(state) + `"`, nil
			}
		}
		state = "" // cache cleared: look again from the start
	}

	var data []byte
	found := ""
	if choice == nil || *choice != "" { // never looked at the share (or the cache is gone)
		select {
		case s.covers.share <- struct{}{}:
		case <-ctx.Done():
			return nil, "", errShareOffline
		}
		var err error
		data, found, err = s.findCover(ctx, id)
		<-s.covers.share // the online search below does not hold up the share lookups
		if err != nil {
			return nil, "", err
		}
	}
	if found == "" && s.coversOnline() && s.covers.onlineDue(id) {
		img, ref, err := s.onlineCover(ctx, id)
		switch {
		case err != nil: // network or rate limit trouble: keep "" and ask again in an hour
			s.covers.onlineFailed(id)
			slog.Debug("online cover lookup failed", "folder", id, "err", err)
		case img != nil:
			data, found = img, "web:"+ref
		default:
			found = "none"
		}
	}
	return s.storeCover(ctx, id, data, found)
}

// storeCover remembers the outcome of a lookup and caches the cover image.
func (s *Server) storeCover(ctx context.Context, id int64, data []byte, found string) ([]byte, string, error) {
	if _, err := s.pool.Exec(ctx, `UPDATE folders SET cover = $2 WHERE id = $1`, id, found); err != nil {
		return nil, "", err
	}
	if data == nil {
		return nil, "", nil
	}
	s.writeCache(s.coverPath(id, found), data)
	return data, `"` + etagOf(found) + `"`, nil
}

// onlineCover searches the web for the release by its tags (album, album artist), else by the
// names parsed from the dir, and its catalog number. nil image and nil error: not found.
func (s *Server) onlineCover(ctx context.Context, id int64) ([]byte, string, error) {
	q, err := s.coverQuery(ctx, id)
	if err != nil {
		return nil, "", err
	}
	raw, ref, err := s.online.Find(ctx, q)
	if err != nil || raw == nil {
		return nil, "", err
	}
	scaled, err := cover.Scale(raw)
	if err != nil {
		return nil, "", nil // not a usable image: counts as not found
	}
	return scaled, ref, nil
}

// coverQuery: what the online search asks for a release.
func (s *Server) coverQuery(ctx context.Context, id int64) (cover.Query, error) {
	var album, albumArtist, relArtist, relTitle, catno, label, code string
	err := s.pool.QueryRow(ctx, `
		SELECT coalesce((SELECT mode() WITHIN GROUP (ORDER BY t.album) FROM tracks t JOIN folders c ON c.id = t.folder_id
				WHERE (c.id = f.id OR (c.parent_id = f.id AND c.is_disc)) AND t.album IS NOT NULL), ''),
			coalesce((SELECT mode() WITHIN GROUP (ORDER BY t.album_artist) FROM tracks t JOIN folders c ON c.id = t.folder_id
				WHERE (c.id = f.id OR (c.parent_id = f.id AND c.is_disc)) AND t.album_artist IS NOT NULL), ''),
			coalesce(f.rel_artist, ''), coalesce(f.rel_title, ''), coalesce(f.catno, ''), coalesce(l.name, ''), coalesce(l.code, '')
		FROM folders f LEFT JOIN labels l ON l.id = f.label_id WHERE f.id = $1`, id).Scan(&album, &albumArtist, &relArtist, &relTitle, &catno, &label, &code)
	if err != nil {
		return cover.Query{}, err
	}
	// no label, catalog number or format in the title: catalogues do not have them there
	title := cover.CleanTitle(cmp.Or(album, relTitle), label, code, catno)
	artist := cmp.Or(albumArtist, relArtist)
	switch strings.ToLower(strings.TrimSpace(artist)) {
	case "va", "v.a.", "various", "various artists", "varios artistas":
		artist = "" // compilations: the title alone
	}
	return cover.Query{Artist: artist, Title: title, Catno: catno}, nil
}

// coverOnline (POST /api/folders/{id}/cover/online) searches the web for a release's cover on
// request, also when an earlier search found nothing. {found: bool}.
func (s *Server) coverOnline(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	if !s.coversOnline() {
		fail(w, http.StatusConflict, "the online cover search is off (PAFS_COVER_ONLINE)")
		return
	}
	var isRelease bool
	var choice *string
	if err := s.pool.QueryRow(r.Context(), `SELECT is_release, cover FROM folders WHERE id = $1`, id).Scan(&isRelease, &choice); errors.Is(err, pgx.ErrNoRows) || (err == nil && !isRelease) {
		fail(w, 404, "release not found")
		return
	} else if err != nil {
		serverError(w, r, err)
		return
	}
	if choice != nil && *choice != "" && *choice != "none" {
		fail(w, http.StatusConflict, "this release has a cover already")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	img, ref, err := s.onlineCover(ctx, id)
	if err != nil {
		fail(w, http.StatusBadGateway, "online search failed: "+err.Error())
		return
	}
	found := "none"
	if img != nil {
		found = "web:" + ref
	}
	if _, _, err := s.storeCover(ctx, id, img, found); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"found": img != nil})
}

// findCover looks for the cover of a release: the best image file in its folder (in any root of
// the library), else the picture embedded in its first track. found is the choice to remember
// ("" = none). errShareOffline when the folder could not be read at all.
func (s *Server) findCover(ctx context.Context, id int64) (data []byte, found string, err error) {
	var rel string
	var roots []string
	err = s.pool.QueryRow(ctx, `SELECT f.path, CASE WHEN cardinality(lb.roots) > 0 THEN lb.roots ELSE ARRAY[lb.root] END
		FROM folders f JOIN libraries lb ON lb.id = f.library_id WHERE f.id = $1`, id).Scan(&rel, &roots)
	if err != nil {
		return nil, "", err
	}

	var files []cover.File
	listed, offline := false, false
	for i, root := range roots {
		dir := filepath.Join(root, filepath.FromSlash(rel))
		var entries []fs.DirEntry
		err := s.withIOTimeout(func() (e error) { entries, e = os.ReadDir(dir); return })
		if errors.Is(err, fs.ErrNotExist) {
			continue // the release lives in another root
		}
		if err != nil {
			slog.Warn("cover: folder not readable", "dir", dir, "err", err)
			offline = true
			continue
		}
		listed = true
		for _, e := range entries {
			if !e.Type().IsRegular() || !cover.IsImage(e.Name()) {
				continue
			}
			if info, err := e.Info(); err == nil {
				files = append(files, cover.File{Name: e.Name(), Size: info.Size(), Root: i})
			}
		}
	}
	if !listed {
		if offline {
			return nil, "", errShareOffline
		}
		return nil, "", nil // gone from every root: the next scan removes it
	}
	for _, f := range cover.Candidates(files) {
		p := filepath.Join(roots[f.Root], filepath.FromSlash(rel), f.Name)
		var raw []byte
		if err := s.withIOTimeout(func() (e error) { raw, e = os.ReadFile(p); return }); err != nil {
			slog.Warn("cover: image not readable", "file", p, "err", err)
			return nil, "", errShareOffline // listed a moment ago: the share is struggling, try later
		}
		b, err := cover.Scale(raw)
		if errors.Is(err, cover.ErrTooLarge) {
			slog.Info("cover: image skipped", "file", p, "err", err)
		}
		if err == nil {
			return b, "file:" + strconv.Itoa(f.Root) + "/" + f.Name, nil
		}
	}

	// no usable image file: the picture in the first track (of the first disc)
	var trackID int64
	var root, dir, name string
	err = s.pool.QueryRow(ctx, `
		SELECT t.id, coalesce(lb.roots[t.root_idx + 1], lb.root), f.path, t.filename
		FROM tracks t JOIN folders f ON f.id = t.folder_id JOIN libraries lb ON lb.id = f.library_id
		WHERE f.id = $1 OR (f.parent_id = $1 AND f.is_disc)
		ORDER BY f.path, t.root_idx, t.file_sort, t.id LIMIT 1`, id).Scan(&trackID, &root, &dir, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	abs := filepath.Join(root, filepath.FromSlash(dir), name)
	var raw []byte
	var readErr error // taglib failing on a readable file just means: no picture
	err = s.withIOTimeout(func() error {
		p := abs
		if local, cleanup, ok := scanner.LocalTagCopy(abs); ok { // the tag region in a few large reads
			defer cleanup()
			p = local
		} else if _, err := os.Stat(abs); err != nil {
			return err
		}
		raw, readErr = taglib.ReadImage(p)
		return nil
	})
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "", nil // moved away: the next scan sorts it out
	case err != nil:
		return nil, "", errShareOffline
	case readErr != nil:
		slog.Debug("cover: no embedded picture", "file", abs, "err", readErr)
	}
	if len(raw) > 0 {
		if b, err := cover.Scale(raw); err == nil {
			return b, "tag:" + strconv.FormatInt(trackID, 10), nil
		}
	}
	return nil, "", nil
}

func (s *Server) ioTimeout() time.Duration {
	if s.cfg.IOTimeout > 0 {
		return s.cfg.IOTimeout
	}
	return time.Minute
}

// withIOTimeout runs a share access and gives up after the IO timeout (a hung SMB call is left
// to finish on its own, like in the scanner).
func (s *Server) withIOTimeout(fn func() error) error {
	done := make(chan error, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("panic", "in", "share access", "panic", v)
				done <- fmt.Errorf("share access failed: %v", v)
			}
		}()
		done <- fn()
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(s.ioTimeout()):
		return errShareOffline
	}
}
