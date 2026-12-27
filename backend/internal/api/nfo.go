package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/encoding/charmap"
)

// The NFO viewer of the release view: the .nfo files of a release dir, read from the share on
// request (one listing, the files themselves), decoded from CP437 and kept in the local cache
// until the dir changes.

const (
	maxNFOs    = 8
	maxNFOSize = 512 << 10
)

type nfoFile struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// releaseNFO (GET /api/folders/{id}/nfo): the NFO files of a release (a disc folder shows its
// release's), [] when it has none.
func (s *Server) releaseNFO(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	var isRelease, isDisc bool
	var parent *int64
	err := s.pool.QueryRow(r.Context(), `SELECT is_release, is_disc, parent_id FROM folders WHERE id = $1`, id).Scan(&isRelease, &isDisc, &parent)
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
	if !isRelease {
		fail(w, 404, "not a release")
		return
	}
	var rel string
	var roots []string
	var mtime time.Time
	err = s.pool.QueryRow(r.Context(), `SELECT f.path, f.dir_mtime, CASE WHEN cardinality(lb.roots) > 0 THEN lb.roots ELSE ARRAY[lb.root] END
		FROM folders f JOIN libraries lb ON lb.id = f.library_id WHERE f.id = $1`, id).Scan(&rel, &mtime, &roots)
	if err != nil {
		serverError(w, r, err)
		return
	}
	cache := filepath.Join(s.cfg.CacheDir, "nfo", fmt.Sprintf("%d-%d.json", id, mtime.Unix()))
	if b, err := os.ReadFile(cache); err == nil {
		w.Header().Set("Content-Type", "application/json")
		w.Write(b)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*s.ioTimeout())
	defer cancel()
	select {
	case s.covers.share <- struct{}{}: // shares the two share slots of the cover lookups
	case <-ctx.Done():
		w.Header().Set("Retry-After", "60")
		fail(w, http.StatusServiceUnavailable, "share busy, try again")
		return
	}
	files, err := s.readNFOs(roots, rel)
	<-s.covers.share
	if errors.Is(err, errShareOffline) {
		w.Header().Set("Retry-After", "60")
		fail(w, http.StatusServiceUnavailable, "nfo not available right now (share offline?)")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	b, err := json.Marshal(files)
	if err != nil {
		serverError(w, r, err)
		return
	}
	s.writeCache(cache, b)
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

// readNFOs lists the release dir in every root and reads its .nfo files (sorted by name, at most
// maxNFOs, each cut at maxNFOSize).
func (s *Server) readNFOs(roots []string, rel string) ([]nfoFile, error) {
	files := []nfoFile{}
	listed, offline := false, false
	for _, root := range roots {
		dir := filepath.Join(root, filepath.FromSlash(rel))
		var entries []fs.DirEntry
		err := s.withIOTimeout(func() (e error) { entries, e = os.ReadDir(dir); return })
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			slog.Warn("nfo: folder not readable", "dir", dir, "err", err)
			offline = true
			continue
		}
		listed = true
		for _, e := range entries {
			if len(files) >= maxNFOs {
				break
			}
			if !e.Type().IsRegular() || !strings.EqualFold(filepath.Ext(e.Name()), ".nfo") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			var raw []byte
			err := s.withIOTimeout(func() error {
				f, err := os.Open(p)
				if err != nil {
					return err
				}
				defer f.Close()
				raw, err = io.ReadAll(io.LimitReader(f, maxNFOSize))
				return err
			})
			if err != nil {
				slog.Warn("nfo: file not readable", "file", p, "err", err)
				return nil, errShareOffline // listed a moment ago: the share is struggling
			}
			files = append(files, nfoFile{Name: e.Name(), Text: decodeNFO(raw)})
		}
	}
	if !listed && offline {
		return nil, errShareOffline
	}
	slices.SortFunc(files, func(a, b nfoFile) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return files, nil
}

// cp437Low: the glyphs of the CP437 control codes, as DOS showed them.
var cp437Low = []rune("\x00☺☻♥♦♣♠•◘○◙♂♀♪♫☼►◄↕‼¶§▬↨↑↓→←∟↔▲▼")

// decodeNFO turns an NFO into text: UTF-8 stays (without BOM), anything else is CP437 with the
// DOS glyphs for control codes (tab, line breaks and ESC of ANSI sequences stay). A SAUCE record
// or anything else after the DOS end-of-file mark is dropped.
func decodeNFO(b []byte) string {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if i := bytes.IndexByte(b, 0x1a); i >= 0 {
		b = b[:i]
	}
	var text string
	if utf8.Valid(b) {
		text = string(b)
	} else if d, err := charmap.CodePage437.NewDecoder().Bytes(b); err == nil {
		text = string(d)
	} else {
		text = string(b)
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == 0x1b:
			return r
		case r == '\r' || r == 0:
			return -1
		case r < 0x20:
			return cp437Low[r]
		case r == 0x7f:
			return '⌂'
		}
		return r
	}, text)
}
