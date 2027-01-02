// Package scanner walks the music libraries and keeps the database in sync with the files.
//
// Pipeline: walker workers (one directory each: upsert folder, diff files against the DB)
// -> tag workers (taglib) -> one batch writer (COPY + ON CONFLICT, BatchSize rows per transaction)
// -> finalize (sweep removed folders, counters, release flags, labels).
package scanner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"plainaudiofs/internal/config"
	"plainaudiofs/internal/db"
	"plainaudiofs/internal/fsx"
	"plainaudiofs/internal/release"
)

type Mode string

const (
	// Quick finds new, moved and removed releases: it lists the dirs releases are in (months, labels)
	// and opens a known release only when its date changed, which it checks for the recent ones.
	Quick Mode = "quick"
	// Full checks the date of every known release.
	Full Mode = "full"
	// Complete opens every dir and compares every file. By hand only.
	Complete Mode = "complete"
)

// recentDays: a release whose dir date is younger may still be copied or repaired, so a quick scan
// looks at its date.
const recentDays = 30

var ErrRunning = errors.New("a scan is already running")

// ErrCancelled: the scan was stopped by the user. What it read so far stays, nothing is deleted.
var ErrCancelled = errors.New("scan stopped by user")

// ErrFinishing: the scan is past reading the shares; it is not stopped halfway through the cleanup.
var ErrFinishing = errors.New("the scan is finishing and cannot be stopped now")

var errNotRunning = errors.New("no scan is running")

// Status is what GET /api/scan/status returns.
type Status struct {
	Running     bool       `json:"running"`
	Mode        Mode       `json:"mode,omitempty"`
	Libraries   string     `json:"libraries,omitempty"` // names when only some libraries are scanned
	Phase       string     `json:"phase,omitempty"`
	Current     string     `json:"current,omitempty"`
	StartedAt   *time.Time `json:"startedAt,omitempty"`
	Dirs        int64      `json:"dirs"`
	Files       int64      `json:"files"`
	Added       int64      `json:"added"`
	Updated     int64      `json:"updated"`
	Removed     int64      `json:"removed"`
	DirsRemoved int64      `json:"dirsRemoved"`
	Errors      int64      `json:"errors"`
	Skipped     int64      `json:"skipped"` // known releases that were not opened
}

type counters struct {
	dirs, files, added, updated, removed, dirsRemoved, errors, skipped atomic.Int64
}

type Scanner struct {
	cfg  *config.Config
	pool *pgxpool.Pool

	running atomic.Bool
	mu      sync.Mutex // guards the fields below
	mode    Mode
	libs    string // names of the scanned libraries, "" = all
	phase   string
	started time.Time
	current atomic.Value // string
	c       counters

	stopWalk context.CancelCauseFunc // set while the scan reads the shares (guarded by mu)

	labels sync.Map // name key -> id, reset per scan

	folderLabels  sync.Map // "name|code" of a label folder -> id, reset per scan
	folderLabelMu sync.Mutex
	artists       sync.Map
	folderArtists sync.Map // artist folders whose spelling was written this scan

	// LABEL_ALIASES and the label folders it can point to, read at the start of each scan
	aliases      release.Aliases
	labelFolders *release.LabelFolders

	OnDone func() // optional callback invoked after a scan finishes
}

func New(cfg *config.Config, pool *pgxpool.Pool) *Scanner {
	return &Scanner{cfg: cfg, pool: pool}
}

func (s *Scanner) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{
		Running: s.running.Load(), Mode: s.mode, Libraries: s.libs, Phase: s.phase,
		Dirs: s.c.dirs.Load(), Files: s.c.files.Load(), Added: s.c.added.Load(), Updated: s.c.updated.Load(),
		Removed: s.c.removed.Load(), DirsRemoved: s.c.dirsRemoved.Load(), Errors: s.c.errors.Load(),
		Skipped: s.c.skipped.Load(),
	}
	if st.Running {
		t := s.started
		st.StartedAt = &t
		st.Current, _ = s.current.Load().(string)
	}
	return st
}

func (s *Scanner) setPhase(p string) {
	s.mu.Lock()
	s.phase = p
	s.mu.Unlock()
	slog.Info("scan phase", "phase", p)
}

// Start runs a scan in the background (libIDs: only these libraries; none = all). It returns
// ErrRunning if one is active or the ai analysis reads the shares.
func (s *Scanner) Start(ctx context.Context, mode Mode, libIDs ...int) error {
	release, err := s.acquire(ctx, mode)
	if err != nil {
		return err
	}
	go func() {
		defer release()
		if err := s.scan(ctx, mode, libIDs...); err != nil {
			slog.Error("scan failed", "err", err)
		}
	}()
	return nil
}

// library is one enabled library during a scan.
type library struct {
	id         int
	name       string
	roots      []string
	labelDirs  bool
	artistDirs bool
	audiobook  bool           // an audiobook library: no labels
	readErrs   atomic.Int64   // ReadDir failures: the sweep is skipped so nothing gets deleted by mistake
	skipped    atomic.Bool    // a root was not scanned (offline share): no sweep either
	down       map[int16]bool // these roots; written before the walk starts
}

// run holds the state of one scan.
type run struct {
	s       *Scanner
	id      int64
	mode    Mode
	libs    []*library // the libraries this scan walks
	allLibs []*library // every enabled library (label folders for the aliases)
	tagJobs chan tagJob
	writes  chan writeItem

	refreshMu sync.Mutex // interim and final folder refresh never overlap

	cancel    context.CancelCauseFunc // emergency stop (share not answering)
	hungCount atomic.Int64
	problems  atomic.Int64

	changedMu sync.Mutex
	pending   *pendingDirs // dirs whose files are not all in the index yet
	seen      seenRoots    // merged libraries: which folder was found in which root

	changed map[int64]struct{} // folders whose files changed: finalize fills label/artist gaps from tags
}

func (r *run) markChanged(id int64) {
	r.changedMu.Lock()
	r.changed[id] = struct{}{}
	r.changedMu.Unlock()
}

// Run scans the given libraries (none = all enabled ones) and blocks until done. Only the scanned
// libraries are swept; the others keep their index untouched.
func (s *Scanner) Run(ctx context.Context, mode Mode, libIDs ...int) error {
	release, err := s.acquire(ctx, mode)
	if err != nil {
		return err
	}
	defer release()
	return s.scan(ctx, mode, libIDs...)
}

// acquire takes the scan lock, or returns ErrRunning. One scan at a time across processes too
// (server and "pafs scan" on the same database); the ai analysis holds the same lock.
func (s *Scanner) acquire(ctx context.Context, mode Mode) (release func(), err error) {
	if !s.running.CompareAndSwap(false, true) {
		return nil, ErrRunning
	}
	defer func() {
		if err != nil {
			s.running.Store(false)
		}
	}()
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(7231002)`).Scan(&locked); err != nil {
		conn.Release()
		return nil, err
	}
	if !locked {
		conn.Release()
		return nil, fmt.Errorf("%w in another process, or the ai analysis is reading the shares", ErrRunning)
	}
	s.mu.Lock()
	s.mode, s.libs, s.phase, s.started = mode, "", "starting", time.Now()
	s.c = counters{}
	s.mu.Unlock()
	s.current.Store("")
	s.labels.Clear()
	s.folderLabels.Clear()
	s.artists.Clear()
	s.folderArtists.Clear()
	return func() {
		conn.Exec(context.Background(), `SELECT pg_advisory_unlock(7231002)`)
		conn.Release()
		s.running.Store(false)
	}, nil
}

// LastStarted: when the last scan of all libraries and the last full (or complete) one began, by hand
// or by schedule; zero = never.
func (s *Scanner) LastStarted(ctx context.Context) (scan, full time.Time, err error) {
	var a, b *time.Time
	err = s.pool.QueryRow(ctx, `SELECT max(started_at), max(started_at) FILTER (WHERE mode IN ('full', 'complete'))
		FROM scan_runs WHERE libraries IS NULL`).Scan(&a, &b)
	if a != nil {
		scan = *a
	}
	if b != nil {
		full = *b
	}
	return scan, full, err
}

// scan does the work of Run while the lock is held.
func (s *Scanner) scan(ctx context.Context, mode Mode, libIDs ...int) (err error) {
	// we hold the lock, so runs still marked running were killed mid-scan
	if _, err := s.pool.Exec(ctx, `UPDATE scan_runs SET status = 'aborted', finished_at = coalesce(finished_at, now()) WHERE status = 'running'`); err != nil {
		return err
	}

	parent := ctx // done only when the program ends, not when the scan is cancelled
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	r := &run{s: s, mode: mode, changed: map[int64]struct{}{}, pending: newPendingDirs(), cancel: cancel}
	rows, err := s.pool.Query(ctx, `SELECT id, name, roots, label_dirs, artist_dirs, kind = 'audiobook' FROM libraries WHERE enabled ORDER BY position`)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		l := &library{}
		if err := rows.Scan(&l.id, &l.name, &l.roots, &l.labelDirs, &l.artistDirs, &l.audiobook); err != nil {
			rows.Close()
			return err
		}
		r.allLibs = append(r.allLibs, l)
		if len(libIDs) == 0 || slices.Contains(libIDs, l.id) {
			r.libs = append(r.libs, l)
			names = append(names, l.name)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(r.libs) == 0 {
		return errors.New("no enabled library to scan")
	}
	var libNames *string
	if len(libIDs) > 0 {
		n := strings.Join(names, ", ")
		libNames = &n
		s.mu.Lock()
		s.libs = n
		s.mu.Unlock()
	}
	if err := s.pool.QueryRow(ctx, `INSERT INTO scan_runs (mode, libraries) VALUES ($1, $2) RETURNING id`, string(mode), libNames).Scan(&r.id); err != nil {
		return err
	}
	slog.Info("scan started", "id", r.id, "mode", mode, "libraries", strings.Join(names, ", "))
	stopProgress := make(chan struct{})
	defer close(stopProgress) // runs before the final status update below (defers are LIFO)
	go s.reportProgress(r.id, stopProgress)
	defer func() {
		status, msg := "done", ""
		if err != nil {
			status, msg = "failed", err.Error()
			if errors.Is(err, context.Canceled) || errors.Is(err, ErrCancelled) {
				status, msg = "cancelled", ""
			}
			// what was written so far stays in the index, so the totals of the libraries must follow
			if parent.Err() == nil {
				if serr := s.RefreshStats(parent); serr != nil {
					slog.Warn("library statistics", "err", serr)
				}
			}
		}
		st := s.Status()
		_, uerr := s.pool.Exec(context.Background(), `
			UPDATE scan_runs SET finished_at = now(), status = $2, message = $3, dirs_seen = $4, files_seen = $5,
				files_added = $6, files_updated = $7, files_removed = $8, dirs_removed = $9, errors = $10
			WHERE id = $1`, r.id, status, msg, st.Dirs, st.Files, st.Added, st.Updated, st.Removed, st.DirsRemoved, st.Errors)
		if uerr != nil {
			slog.Error("scan_runs update", "err", uerr)
		}
		s.setPhase("")
		slog.Info("scan finished", "id", r.id, "status", status, "dirs", st.Dirs, "files", st.Files,
			"added", st.Added, "updated", st.Updated, "removed", st.Removed, "dirsRemoved", st.DirsRemoved,
			"skipped", st.Skipped, "errors", st.Errors, "took", time.Since(s.started).Round(time.Millisecond))
	}()

	r.loadAliases()

	var hasTracks bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tracks)`).Scan(&hasTracks); err != nil {
		return err
	}
	if !hasTracks {
		s.setPhase("dropping search indexes for first import")
		for name := range db.SearchIndexes {
			if _, err := s.pool.Exec(ctx, `DROP INDEX IF EXISTS `+name); err != nil {
				return err
			}
		}
		// rebuild them even when the scan fails or is cancelled
		defer func() {
			if err := db.EnsureSearchIndexes(context.Background(), s.pool); err != nil {
				slog.Error("rebuilding search indexes", "err", err)
			}
		}()
	}

	s.setPhase("walking")
	s.mu.Lock()
	s.stopWalk = cancel // Cancel() works from here until the walk is done
	s.mu.Unlock()
	err = r.walkAll(ctx)
	s.mu.Lock()
	s.stopWalk = nil
	s.mu.Unlock()
	if errors.Is(context.Cause(ctx), ErrCancelled) {
		return ErrCancelled // whatever the walk ran into while stopping
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return context.Cause(ctx) // cancelled, or errShareHung: no finalize, nothing deleted
	}
	if err := r.finalize(ctx); err != nil {
		return fmt.Errorf("finalize: %w", err)
	}
	if !hasTracks {
		s.setPhase("building search indexes")
		if err := db.EnsureSearchIndexes(ctx, s.pool); err != nil {
			return err
		}
	}
	s.setPhase("analyze")
	if _, err := s.pool.Exec(ctx, `ANALYZE folders, tracks, labels, artists`); err != nil {
		return err
	}
	if s.OnDone != nil {
		s.OnDone()
	}
	return nil
}

// Cancel stops the running scan while it reads the shares (ErrFinishing afterwards).
func (s *Scanner) Cancel() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopWalk != nil {
		s.stopWalk(ErrCancelled)
		return nil
	}
	if s.running.Load() {
		return ErrFinishing
	}
	return errNotRunning
}

// reportProgress writes the live counters to scan_runs every 2 s, so the web UI shows a scan
// that runs in another process ("pafs scan").
func (s *Scanner) reportProgress(id int64, stop <-chan struct{}) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			st := s.Status()
			var cancel bool
			err := s.pool.QueryRow(context.Background(), `
				UPDATE scan_runs SET phase = $2, current_path = $3, dirs_seen = $4, files_seen = $5, files_added = $6,
					files_updated = $7, files_removed = $8, dirs_removed = $9, errors = $10, updated_at = now()
				WHERE id = $1 AND status = 'running' RETURNING cancel_requested`,
				id, st.Phase, st.Current, st.Dirs, st.Files, st.Added, st.Updated, st.Removed, st.DirsRemoved, st.Errors).Scan(&cancel)
			if cancel { // asked for by the server while this scan runs in another process ("pafs scan")
				s.Cancel()
			}
			if err != nil {
				slog.Debug("scan progress", "err", err)
			}
		}
	}
}

// loadAliases reads LABEL_ALIASES and the label folder names of the label libraries, so edits
// to the file apply on the next scan. A missing or unreadable file only logs a warning.
func (r *run) loadAliases() {
	s := r.s
	s.aliases, s.labelFolders = nil, nil
	if s.cfg.LabelAliases == "" {
		return
	}
	a, err := release.LoadAliases(s.cfg.LabelAliases)
	if err != nil {
		slog.Warn("label aliases not loaded", "file", s.cfg.LabelAliases, "err", err)
		return
	}
	var dirs []string
	for _, lib := range r.allLibs { // all libraries: an NFO label may point to a folder in another one
		if !lib.labelDirs {
			continue
		}
		for _, root := range lib.roots {
			entries, err := os.ReadDir(root)
			if err != nil {
				continue // checkRoot reports it
			}
			for _, e := range entries {
				if fsx.IsDir(root, e, s.cfg.FollowSymlinks) && !s.cfg.HideDirs.MatchString(e.Name()) && !strings.HasPrefix(e.Name(), "_") {
					dirs = append(dirs, e.Name())
				}
			}
		}
	}
	s.aliases, s.labelFolders = a, release.NewLabelFolders(dirs)
	slog.Info("label aliases loaded", "file", s.cfg.LabelAliases, "aliases", len(a), "labelFolders", len(dirs))
}

// walkAll runs the walker, tag and writer stages until every directory is processed.
func (r *run) walkAll(ctx context.Context) error {
	s := r.s
	r.tagJobs = make(chan tagJob, 4096)
	r.writes = make(chan writeItem, 4096)

	var writerErr error
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		writerErr = r.writer(ctx)
	}()

	// SCAN_MAX_FILES_PER_SEC: one tick per file read
	var limit <-chan time.Time
	if s.cfg.MaxFilesPerSec > 0 {
		t := time.NewTicker(time.Second / time.Duration(s.cfg.MaxFilesPerSec))
		defer t.Stop()
		limit = t.C
	}
	var tagWG sync.WaitGroup
	for i := 0; i < s.cfg.TagWorkers; i++ {
		tagWG.Add(1)
		go func() {
			defer tagWG.Done()
			for j := range r.tagJobs {
				if ctx.Err() != nil { // stopped: drain the queue without reading
					j.lib.readErrs.Add(1)
					continue
				}
				if limit != nil {
					select {
					case <-limit:
					case <-ctx.Done():
						j.lib.readErrs.Add(1)
						continue
					}
				}
				rec, err := withTimeout(s.cfg.IOTimeout, func() (*trackRecord, error) { return s.readTrack(j), nil })
				if errors.Is(err, errTimeout) {
					r.hung(j.abs)
				}
				if rec == nil { // unreadable or timed out: not indexed, and no sweep for this library
					j.lib.readErrs.Add(1)
					if err == nil {
						err = errors.New("not readable (network error)")
					}
					r.problem(j.abs, err)
					r.pending.unread(j.folderID)
					r.pending.done(j.folderID)
					continue
				}
				r.writes <- writeItem{rec: rec}
			}
		}()
	}

	q := newQueue()
	for _, lib := range r.libs {
		for i, root := range lib.roots {
			if err := r.io(root, func() error { return r.checkRoot(ctx, lib, i) }); err != nil {
				slog.Warn("library root skipped", "library", lib.name, "root", root, "reason", err)
				lib.skipped.Store(true)
				if lib.down == nil {
					lib.down = map[int16]bool{}
				}
				lib.down[int16(i)] = true
				s.c.errors.Add(1)
				continue
			}
			q.push(dirTask{lib: lib, root: int16(i), name: lib.name})
		}
	}
	var walkWG sync.WaitGroup
	for i := 0; i < s.cfg.DirConcurrency; i++ {
		walkWG.Add(1)
		go func() {
			defer walkWG.Done()
			for {
				t, ok := q.pop()
				if !ok {
					return
				}
				if ctx.Err() == nil {
					for _, child := range r.processDir(ctx, t) {
						q.push(child)
					}
					if ctx.Err() == nil {
						r.pending.done(t.parentID)
					}
				}
				q.done()
			}
		}()
	}
	stopRefresh := make(chan struct{})
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		tick := time.NewTicker(90 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stopRefresh:
				return
			case <-tick.C:
				if err := r.refreshFolders(ctx, false); err != nil && ctx.Err() == nil {
					slog.Warn("interim folder refresh", "err", err)
				}
			}
		}
	}()
	walkWG.Wait()
	close(stopRefresh)
	<-refreshDone
	close(r.tagJobs)
	tagWG.Wait()
	close(r.writes)
	<-writerDone
	return writerErr
}

// checkRoot refuses to scan a root that is gone or suddenly empty while the database has tracks
// from it: that is an unmounted share, and a sweep would delete its part of the index.
func (r *run) checkRoot(ctx context.Context, lib *library, idx int) error {
	entries, err := os.ReadDir(lib.roots[idx])
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return nil
	}
	var known bool
	if err := r.s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tracks t JOIN folders f ON f.id = t.folder_id
		WHERE f.library_id = $1 AND t.root_idx = $2)`, lib.id, idx).Scan(&known); err != nil {
		return err
	}
	if known {
		return errors.New("root is empty but the index has folders (unmounted share?)")
	}
	return nil
}

// queue is a LIFO work queue that ends when it is empty and no worker is busy.
type queue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	items  []dirTask
	active int
	closed bool
}

func newQueue() *queue {
	q := &queue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *queue) push(t dirTask) {
	q.mu.Lock()
	q.items = append(q.items, t)
	q.mu.Unlock()
	q.cond.Signal()
}

func (q *queue) pop() (dirTask, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 {
		if q.closed || q.active == 0 {
			q.closed = true
			q.cond.Broadcast()
			return dirTask{}, false
		}
		q.cond.Wait()
	}
	t := q.items[len(q.items)-1]
	q.items = q.items[:len(q.items)-1]
	q.active++
	return t, true
}

func (q *queue) done() {
	q.mu.Lock()
	q.active--
	if q.active == 0 && len(q.items) == 0 {
		q.closed = true
	}
	q.mu.Unlock()
	q.cond.Broadcast()
}
