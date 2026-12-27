package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/db"
	"plainaudiofs/internal/fsx"
)

type libraryInput struct {
	Name       *string  `json:"name"`
	Roots      []string `json:"roots"`
	LabelDirs  *bool    `json:"labelDirs"`
	ArtistDirs *bool    `json:"artistDirs"` // first level are artist folders (excludes labelDirs)
	Kind       *string  `json:"kind"`       // "music" or "audiobook"
}

// PathCheck is the answer of the "check" button: can the server read this folder, what is in it.
type PathCheck struct {
	Path    string   `json:"path"`
	OK      bool     `json:"ok"`
	Error   string   `json:"error,omitempty"`
	Folders int      `json:"folders"`
	Sample  []string `json:"sample"`
}

// checkPath reads a folder with a time limit: shares on a failing disk can hang for minutes.
func checkPath(p string) PathCheck {
	res := PathCheck{Path: p, Sample: []string{}}
	type out struct {
		entries []os.DirEntry
		err     error
	}
	ch := make(chan out, 1)
	go func() {
		st, err := os.Stat(p)
		if err == nil && !st.IsDir() {
			err = errors.New("not a folder")
		}
		var e []os.DirEntry
		if err == nil {
			e, err = os.ReadDir(p)
		}
		ch <- out{e, err}
	}()
	select {
	case o := <-ch:
		if o.err != nil {
			res.Error = o.err.Error()
			return res
		}
		for _, e := range o.entries {
			if fsx.IsDir(p, e, true) { // junctions and links count: the check shows what a scan would find
				res.Folders++
				if len(res.Sample) < 8 {
					res.Sample = append(res.Sample, e.Name())
				}
			}
		}
		sort.Strings(res.Sample)
		res.OK = true
	case <-time.After(15 * time.Second):
		res.Error = "no answer within 15 s (share offline or hanging?)"
	}
	return res
}

func cleanRoots(in []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, r := range in {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		r = filepath.Clean(r)
		key := strings.ToLower(r)
		if seen[key] {
			return nil, fmt.Errorf("path listed twice: %s", r)
		}
		seen[key] = true
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, errors.New("at least one path is needed")
	}
	return out, nil
}

// scanBusy: changing roots or deleting a library while a scan writes into it would clash.
func (s *Server) scanBusy(ctx context.Context) bool {
	if s.scanner.Status().Running {
		return true
	}
	var busy bool
	s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scan_runs WHERE status = 'running' AND updated_at > now() - interval '30 seconds')`).Scan(&busy)
	return busy
}

func (s *Server) adminLibraries(w http.ResponseWriter, r *http.Request) {
	libs, err := db.ListLibraries(r.Context(), s.pool)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if libs == nil {
		libs = []db.LibraryRow{}
	}
	writeJSON(w, 200, libs)
}

func (s *Server) checkLibraryPath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil || strings.TrimSpace(req.Path) == "" {
		fail(w, 400, "expected {path}")
		return
	}
	writeJSON(w, 200, checkPath(filepath.Clean(strings.TrimSpace(req.Path))))
}

// validate checks name and roots; every root must be readable right now.
func validateLibrary(name *string, roots []string, needAll bool) ([]string, error) {
	if name != nil {
		n := strings.TrimSpace(*name)
		if n == "" || len(n) > 64 || strings.ContainsAny(n, "/\\") {
			return nil, errors.New("the name must be 1-64 characters without / or \\")
		}
		*name = n
	}
	if roots == nil && !needAll {
		return nil, nil
	}
	cleaned, err := cleanRoots(roots)
	if err != nil {
		return nil, err
	}
	for _, p := range cleaned {
		if c := checkPath(p); !c.OK {
			return nil, fmt.Errorf("%s: %s", p, c.Error)
		}
	}
	return cleaned, nil
}

// validKind: nil (unchanged) or one of the library kinds.
func validKind(k *string) bool {
	return k == nil || *k == db.KindMusic || *k == db.KindAudiobook
}

func (s *Server) createLibrary(w http.ResponseWriter, r *http.Request) {
	var req libraryInput
	if err := readJSON(r, &req); err != nil || req.Name == nil {
		fail(w, 400, "expected {name, roots, labelDirs?, artistDirs?, kind?}")
		return
	}
	if !validKind(req.Kind) {
		fail(w, 400, "kind must be music or audiobook")
		return
	}
	kind := db.KindMusic
	if req.Kind != nil {
		kind = *req.Kind
	}
	roots, err := validateLibrary(req.Name, req.Roots, true)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	labels, artists := req.LabelDirs != nil && *req.LabelDirs, req.ArtistDirs != nil && *req.ArtistDirs
	if labels && artists {
		fail(w, 400, "label folders and artist folders exclude each other")
		return
	}
	id, err := db.CreateLibrary(r.Context(), s.pool, *req.Name, roots, labels, artists, kind)
	if errors.Is(err, db.ErrLibraryExists) {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 201, map[string]int{"id": id})
}

func (s *Server) updateLibrary(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	var req libraryInput
	if !ok || readJSON(r, &req) != nil {
		fail(w, 400, "expected {name?, roots?, labelDirs?, artistDirs?, kind?}")
		return
	}
	if !validKind(req.Kind) {
		fail(w, 400, "kind must be music or audiobook")
		return
	}
	roots, err := validateLibrary(req.Name, req.Roots, false)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	modeChange := req.LabelDirs != nil || req.ArtistDirs != nil
	if req.LabelDirs != nil && req.ArtistDirs != nil && *req.LabelDirs && *req.ArtistDirs {
		fail(w, 400, "label folders and artist folders exclude each other")
		return
	}
	if (roots != nil || modeChange || req.Kind != nil) && s.scanBusy(r.Context()) {
		fail(w, http.StatusConflict, "a scan is running: change paths, the kind or the folder mode when it has finished")
		return
	}
	var oldRoots []string
	if roots != nil {
		s.pool.QueryRow(r.Context(), `SELECT roots FROM libraries WHERE id = $1`, id).Scan(&oldRoots)
	}
	var oldArtists bool
	if modeChange {
		s.pool.QueryRow(r.Context(), `SELECT artist_dirs FROM libraries WHERE id = $1`, id).Scan(&oldArtists)
	}
	var oldKind string
	if req.Kind != nil {
		s.pool.QueryRow(r.Context(), `SELECT kind FROM libraries WHERE id = $1`, id).Scan(&oldKind)
	}
	err = db.UpdateLibrary(r.Context(), s.pool, int(id), req.Name, roots, req.LabelDirs, req.ArtistDirs, req.Kind)
	if err == nil && req.Kind != nil && *req.Kind != oldKind {
		// music <-> audiobook: labels and the artist counts follow right away (no share access)
		err = s.scanner.RecountKinds(r.Context())
		s.startAudiobookGenres() // an audiobook library gets its genres worked out
		s.genOpts.reset()
	}
	if err == nil && modeChange {
		var nowArtists bool
		s.pool.QueryRow(r.Context(), `SELECT artist_dirs FROM libraries WHERE id = $1`, id).Scan(&nowArtists)
		if nowArtists != oldArtists {
			// artist folders on/off: the artists of the indexed releases change right away (no share access)
			_, err = s.scanner.Reparse(r.Context(), int(id))
		}
	}
	if err == nil && removesRoot(oldRoots, roots) {
		// the removed root's tracks are gone: fix counters and release flags now, not at the next scan
		err = s.scanner.Recount(r.Context())
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fail(w, 404, "library not found")
	case errors.Is(err, db.ErrLibraryExists):
		fail(w, http.StatusConflict, err.Error())
	case err != nil:
		serverError(w, r, err)
	default:
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
}

func removesRoot(old, roots []string) bool {
	for _, o := range old {
		if !slices.Contains(roots, o) {
			return true
		}
	}
	return false
}

func (s *Server) deleteLibrary(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	if s.scanBusy(r.Context()) {
		fail(w, http.StatusConflict, "a scan is running: delete the library when it has finished")
		return
	}
	err := db.DeleteLibrary(r.Context(), s.pool, int(id))
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "library not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) reorderLibraries(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) == 0 {
		fail(w, 400, "expected {ids: [...]}")
		return
	}
	if err := db.ReorderLibraries(r.Context(), s.pool, req.IDs); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
