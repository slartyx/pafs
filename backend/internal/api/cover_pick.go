package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/cover"
)

// Another cover for a release, picked by the admin: the images in the release dir and what the
// online sources offer. The candidates live in memory for a while under random ids (the browser
// shows previews through the server: the page loads no images from elsewhere); the pick is stored
// like a found cover (folders.cover = "file:…" or "web:…").

const pickTTL = 30 * time.Minute

type coverPick struct {
	folder  int64
	source  string // folder, musicbrainz, deezer, itunes, discogs
	title   string
	choice  string // what folders.cover gets
	file    string // folder images: the path on the share
	web     cover.Candidate
	mu      sync.Mutex
	raw     []byte // the image, once loaded
	expires time.Time
}

type coverPicks struct {
	mu   sync.Mutex
	byID map[string]*coverPick
}

func (p *coverPicks) put(c *coverPick) string {
	b := make([]byte, 12)
	rand.Read(b)
	id := hex.EncodeToString(b)
	now := time.Now()
	c.expires = now.Add(pickTTL)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byID == nil {
		p.byID = map[string]*coverPick{}
	}
	for k, v := range p.byID {
		if v.expires.Before(now) {
			delete(p.byID, k)
		}
	}
	p.byID[id] = c
	return id
}

func (p *coverPicks) get(id string) *coverPick {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.byID[id]; c != nil && c.expires.After(time.Now()) {
		return c
	}
	return nil
}

// releaseOf: a disc folder stands for its release; ok=false when id is no release.
func (s *Server) releaseOf(ctx context.Context, id int64) (int64, bool, error) {
	var isRelease, isDisc bool
	var parent *int64
	err := s.pool.QueryRow(ctx, `SELECT is_release, is_disc, parent_id FROM folders WHERE id = $1`, id).Scan(&isRelease, &isDisc, &parent)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if isDisc && parent != nil {
		return *parent, true, nil
	}
	return id, isRelease, nil
}

type pickItem struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Title   string `json:"title"`
	Current bool   `json:"current"`
}

// coverCandidates (GET /api/folders/{id}/cover/candidates, admin): the covers to pick from.
func (s *Server) coverCandidates(w http.ResponseWriter, r *http.Request) {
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
	var rel string
	var roots []string
	var current *string
	err = s.pool.QueryRow(r.Context(), `SELECT f.path, f.cover, CASE WHEN cardinality(lb.roots) > 0 THEN lb.roots ELSE ARRAY[lb.root] END
		FROM folders f JOIN libraries lb ON lb.id = f.library_id WHERE f.id = $1`, id).Scan(&rel, &current, &roots)
	if err != nil {
		serverError(w, r, err)
		return
	}
	items := []pickItem{}
	add := func(c *coverPick) {
		items = append(items, pickItem{ID: s.picks.put(c), Source: c.source, Title: c.title, Current: current != nil && *current == c.choice})
	}
	problems := []string{}

	// the images in the release dir (listing only; the previews read them)
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	select {
	case s.covers.share <- struct{}{}:
		for i, root := range roots {
			dir := filepath.Join(root, filepath.FromSlash(rel))
			var entries []fs.DirEntry
			err := s.withIOTimeout(func() (e error) { entries, e = os.ReadDir(dir); return })
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				problems = append(problems, "release dir not readable (share offline?)")
				continue
			}
			for _, e := range entries {
				if e.Type().IsRegular() && cover.IsImage(e.Name()) {
					add(&coverPick{folder: id, source: "folder", title: e.Name(), choice: "file:" + strconv.Itoa(i) + "/" + e.Name(), file: filepath.Join(dir, e.Name())})
				}
			}
		}
		<-s.covers.share
	case <-ctx.Done():
		problems = append(problems, "share busy")
	}

	if s.coversOnline() {
		q, err := s.coverQuery(ctx, id)
		if err != nil {
			serverError(w, r, err)
			return
		}
		cands, err := s.online.Candidates(ctx, q)
		if err != nil {
			problems = append(problems, "online search failed: "+err.Error())
		}
		for _, c := range cands {
			add(&coverPick{folder: id, source: c.Source, title: c.Title, choice: "web:" + c.Ref, web: c})
		}
	}
	writeJSON(w, 200, map[string]any{"items": items, "problems": problems})
}

// pickImage loads the image of a candidate (once).
func (s *Server) pickImage(ctx context.Context, c *coverPick) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.raw != nil {
		return c.raw, nil
	}
	var raw []byte
	var err error
	if c.file != "" {
		select {
		case s.covers.share <- struct{}{}:
		case <-ctx.Done():
			return nil, errShareOffline
		}
		err = s.withIOTimeout(func() (e error) { raw, e = os.ReadFile(c.file); return })
		<-s.covers.share
	} else {
		raw, err = s.online.Image(ctx, c.web)
	}
	if err != nil {
		return nil, err
	}
	c.raw = raw
	return raw, nil
}

// coverPickPreview (GET /api/cover-picks/{pick}, admin): a small copy of a candidate.
func (s *Server) coverPickPreview(w http.ResponseWriter, r *http.Request) {
	c := s.picks.get(r.PathValue("pick"))
	if c == nil {
		fail(w, 404, "gone, search again")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	raw, err := s.pickImage(ctx, c)
	if err != nil {
		slog.Debug("cover pick preview", "source", c.source, "err", err)
		fail(w, http.StatusBadGateway, "image not available")
		return
	}
	if raw == nil {
		fail(w, 404, "no image")
		return
	}
	b, err := cover.ScaleTo(raw, cover.ThumbSide)
	if err != nil {
		fail(w, 404, "not an image")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=1800")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

// coverPick (POST /api/folders/{id}/cover/pick {pick}, admin): makes a candidate the cover.
func (s *Server) coverPick(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	var req struct {
		Pick string `json:"pick"`
	}
	if !ok || readJSON(r, &req) != nil {
		fail(w, 400, "expected {pick}")
		return
	}
	id, ok, err := s.releaseOf(r.Context(), id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	c := s.picks.get(req.Pick)
	if !ok || c == nil || c.folder != id {
		fail(w, 404, "gone, search again")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	raw, err := s.pickImage(ctx, c)
	if err != nil || raw == nil {
		fail(w, http.StatusBadGateway, "image not available")
		return
	}
	scaled, err := cover.Scale(raw)
	if err != nil {
		if errors.Is(err, cover.ErrTooLarge) {
			fail(w, 400, err.Error())
			return
		}
		fail(w, 400, "not a usable image")
		return
	}
	if _, _, err := s.storeCover(ctx, id, scaled, c.choice); err != nil {
		serverError(w, r, err)
		return
	}
	slog.Info("cover picked", "folder", id, "choice", c.choice, "user", currentUser(r).Username)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// A cover added by hand (admin): an image file or a pasted image (the request body, image/*), or
// an image URL ({url}) the server fetches. Scaled like any other cover and kept in cover_uploads.

const maxUpload = 15 << 20

// publicClient fetches an image URL an admin pasted: http(s) only, no private, loopback or
// link-local addresses (the server must not become a way into the local network), small and quick.
var publicClient = &http.Client{
	Timeout: 20 * time.Second,
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 10 * time.Second,
			Control: func(network, address string, _ syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return err
				}
				ip := net.ParseIP(host)
				if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
					ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
					return fmt.Errorf("address %s is not public", host)
				}
				return nil
			},
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		return nil
	},
}

func fetchImage(ctx context.Context, raw string) ([]byte, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("not an http(s) url")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (plain.audio.fs cover)") // some image hosts refuse unknown clients
	req.Header.Set("Accept", "image/*")
	resp, err := publicClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the image host answered %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxUpload+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxUpload {
		return nil, errors.New("image larger than 15 MB")
	}
	return b, nil
}

// coverUpload (POST /api/folders/{id}/cover/upload, admin).
func (s *Server) coverUpload(w http.ResponseWriter, r *http.Request) {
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
	var raw []byte
	source := "file"
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var req struct {
			URL string `json:"url"`
		}
		if readJSON(r, &req) != nil || req.URL == "" {
			fail(w, 400, "expected {url} or an image as the body")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if raw, err = fetchImage(ctx, req.URL); err != nil {
			fail(w, http.StatusBadGateway, "could not load the image: "+err.Error())
			return
		}
		source = req.URL
	} else {
		if raw, err = io.ReadAll(http.MaxBytesReader(w, r.Body, maxUpload)); err != nil {
			fail(w, http.StatusRequestEntityTooLarge, "image larger than 15 MB")
			return
		}
	}
	scaled, err := cover.Scale(raw)
	if err != nil {
		if errors.Is(err, cover.ErrTooLarge) {
			fail(w, 400, err.Error())
			return
		}
		fail(w, 400, "not an image this server can read (jpeg, png, gif, webp)")
		return
	}
	choice := "upload:" + strconv.FormatInt(time.Now().UnixNano(), 36) // a new choice: browsers fetch it anew
	if _, err := s.pool.Exec(r.Context(), `INSERT INTO cover_uploads (folder_id, data, source, created_by) VALUES ($1, $2, $3, $4)
		ON CONFLICT (folder_id) DO UPDATE SET data = EXCLUDED.data, source = EXCLUDED.source, created_at = now(), created_by = EXCLUDED.created_by`,
		id, scaled, source, currentUser(r).Username); err != nil {
		serverError(w, r, err)
		return
	}
	if _, _, err := s.storeCover(r.Context(), id, scaled, choice); err != nil {
		serverError(w, r, err)
		return
	}
	slog.Info("cover added by hand", "folder", id, "source", source, "user", currentUser(r).Username)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// coverQueryInfo (GET /api/folders/{id}/cover/query, admin): what the cover search asks for (the
// cleaned title), for the link to an image search in the cover view.
func (s *Server) coverQueryInfo(w http.ResponseWriter, r *http.Request) {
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
	q, err := s.coverQuery(r.Context(), id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]string{"artist": q.Artist, "title": q.Title, "catno": q.Catno})
}
