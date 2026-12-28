package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/cast"
	"plainaudiofs/internal/transcode"
)

// streamAuth lets cast devices in with a signed ?st= token (they have no session cookie);
// everybody else needs the session as on every other route. The token only opens this one track.
func (s *Server) streamAuth(h http.HandlerFunc) http.HandlerFunc {
	return s.tokenAuth(h, (*auth.StreamSigner).Verify)
}

// coverAuth is streamAuth for the cover of a release: a cover token opens this one cover only.
func (s *Server) coverAuth(h http.HandlerFunc) http.HandlerFunc {
	return s.tokenAuth(h, (*auth.StreamSigner).VerifyCover)
}

func (s *Server) tokenAuth(h http.HandlerFunc, verify func(*auth.StreamSigner, string, int64, time.Time) (auth.TokenOwner, error)) http.HandlerFunc {
	cookie := s.user(h)
	return func(w http.ResponseWriter, r *http.Request) {
		tok := r.URL.Query().Get("st")
		if tok == "" {
			cookie(w, r)
			return
		}
		id, ok := pathID(r)
		if !ok {
			fail(w, 400, "bad id")
			return
		}
		signer, err := s.auth.StreamSigner(r.Context())
		if err != nil {
			serverError(w, r, err)
			return
		}
		owner, err := verify(signer, tok, id, time.Now())
		if err != nil {
			fail(w, http.StatusUnauthorized, err.Error())
			return
		}
		u, err := s.auth.TokenUser(r.Context(), owner)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if u.ID == 0 {
			fail(w, http.StatusUnauthorized, "link no longer valid")
			return
		}
		// no cookies involved, so any origin may read it (custom Cast receivers fetch with CORS)
		w.Header().Set("Access-Control-Allow-Origin", "*")
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	}
}

// streamTokenTTL: devices request ranges again when seeking or after a long pause.
const streamTokenTTL = 24 * time.Hour

// linkSigner signs the URL paths cast devices fetch tracks and covers with, on behalf of one user.
type linkSigner struct {
	signer *auth.StreamSigner
	owner  auth.TokenOwner
}

func (s *Server) linkSigner(ctx context.Context, userID int64) (linkSigner, error) {
	signer, err := s.auth.StreamSigner(ctx)
	if err != nil {
		return linkSigner{}, err
	}
	owner, err := s.auth.TokenOwner(ctx, userID)
	return linkSigner{signer, owner}, err
}

func (l linkSigner) stream(trackID int64) string {
	return fmt.Sprintf("/api/stream/%d?st=%s", trackID, l.signer.Sign(trackID, l.owner, time.Now().Add(streamTokenTTL)))
}

// cover is the path of the cover of the release folderID.
func (l linkSigner) cover(folderID int64) string {
	return fmt.Sprintf("/api/folders/%d/cover?st=%s", folderID, l.signer.SignCover(folderID, l.owner, time.Now().Add(streamTokenTTL)))
}

// stream serves an audio file with Range support (206 Partial Content, If-Range, HEAD) so
// playback starts at once and seeking only fetches the needed bytes. The client only sends a
// track id; the path comes from the database and must stay inside the library root.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	var root, dir, name string
	var format int16
	var durationMs int64
	err := s.pool.QueryRow(r.Context(), `
		SELECT coalesce(lb.roots[t.root_idx + 1], lb.root), f.path, t.filename, t.format, coalesce(t.duration_ms, 0)
		FROM tracks t JOIN folders f ON f.id = t.folder_id JOIN libraries lb ON lb.id = f.library_id
		WHERE t.id = $1`, id).Scan(&root, &dir, &name, &format, &durationMs)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "track not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	abs := filepath.Join(root, filepath.FromSlash(dir), name)
	if rel, err := filepath.Rel(root, abs); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		fail(w, 400, "invalid path")
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		fail(w, 404, "file not available (moved or share offline?)")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		fail(w, 404, "file not available")
		return
	}
	// ?quality= (q is taken: cast devices carry their queue entry in it)
	if q := r.URL.Query().Get("quality"); q != "" && q != "original" {
		f.Close() // ffmpeg opens the file itself
		s.transcode(w, r, abs, q, durationMs)
		return
	}
	h := w.Header()
	ct := "audio/mpeg"
	if format == 2 {
		ct = "audio/flac"
	}
	h.Set("Content-Type", ct)
	if r.URL.Query().Get("st") != "" {
		// a cast device: DLNA renderers (TVs) want to know that the stream is seekable
		h.Set("transferMode.dlna.org", "Streaming")
		h.Set("contentFeatures.dlna.org", cast.DLNAFeatures(ct))
	}
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("ETag", fmt.Sprintf(`"%x-%x"`, st.Size(), st.ModTime().UnixNano()))
	http.ServeContent(w, r, "", st.ModTime().Truncate(time.Second), f)
}

// transcodeWait: a request waits this long for a free transcoder before it gets 503.
const transcodeWait = 10 * time.Second

// transcode streams the file through ffmpeg (?quality=opus128&t=73.5). A live stream has no length and
// no byte ranges: the player seeks by asking again with another t, and takes the duration from the
// index (also sent as X-Content-Duration, which Firefox understands).
func (s *Server) transcode(w http.ResponseWriter, r *http.Request, file, quality string, durationMs int64) {
	p, ok := transcode.Profiles[quality]
	if !ok {
		fail(w, 400, "unknown quality "+quality)
		return
	}
	if s.ffmpeg == nil {
		fail(w, http.StatusNotImplemented, "transcoding is not available (no ffmpeg, see PAFS_FFMPEG)")
		return
	}
	var start float64
	if v := r.URL.Query().Get("t"); v != "" {
		t, err := strconv.ParseFloat(v, 64)
		if err != nil || t < 0 || math.IsNaN(t) || math.IsInf(t, 0) {
			fail(w, 400, "bad t")
			return
		}
		start = t
	}
	h := w.Header()
	h.Set("Content-Type", p.ContentType)
	h.Set("Cache-Control", "no-store")
	h.Set("Accept-Ranges", "none")
	h.Set("X-Pafs-Offset", strconv.FormatFloat(start, 'f', 3, 64))
	if durationMs > 0 {
		h.Set("X-Content-Duration", strconv.FormatFloat(max(float64(durationMs)/1000-start, 0), 'f', 3, 64))
	}
	if r.Method == http.MethodHead {
		return
	}
	// a limited number of ffmpeg processes: they read from the (possibly weak) shares
	select {
	case s.transcodes <- struct{}{}:
		defer func() { <-s.transcodes }()
	case <-time.After(transcodeWait):
		fail(w, http.StatusServiceUnavailable, "too many transcodes running, try again")
		return
	case <-r.Context().Done():
		return
	}
	if err := s.ffmpeg.Stream(r.Context(), w, p, file, start); err != nil {
		slog.Warn("transcode failed", "file", filepath.Base(file), "quality", quality, "err", err)
		h.Del("X-Content-Duration")
		fail(w, http.StatusBadGateway, "transcoding failed")
	}
}
