package api

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"plainaudiofs/internal/embed"
)

// The ai analysis (vectors for "similar" and the sound search) run by the server itself, managed
// under settings > ai search: start switches EMBED_AUTO on (kept like a server setting), then the
// server analyses the tracks without a vector in the allowed hours (EMBED_HOURS), night after
// night until all are done; stop switches it off and ends a running analysis. "test" analyses 200
// random tracks at once, for an estimate. The brakes of embed.Indexer apply (one excerpt read at
// a time at EMBED_PER_SEC, IO timeout, stop when the share hangs, never during a scan).

type indexResult struct {
	Mode     string    `json:"mode"` // all, test
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Done     int64     `json:"done"`
	Failed   int64     `json:"failed"`
	MB       int64     `json:"mb"`
	PerTrack int64     `json:"perTrackMs"` // wall time per track: the pace of the whole run
	Stopped  string    `json:"stopped,omitempty"`
	Error    string    `json:"error,omitempty"`
}

type indexRun struct {
	mu      sync.Mutex
	running string // "", all, test
	started time.Time
	cancel  context.CancelFunc
	last    *indexResult
	pause   time.Time // after trouble (share hung, embedder down, a scan): not before then
}

// StartIndexer looks every minute whether the analysis should run (EMBED_AUTO, hours, work left).
func (s *Server) StartIndexer(ctx context.Context) {
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.indexTick(ctx)
			}
		}
	}()
}

// indexTick starts the nightly analysis when it is on, in its hours and has work left.
func (s *Server) indexTick(ctx context.Context) {
	if s.emb == nil || !s.cfg.EmbedAuto {
		return
	}
	if ok, err := embed.InHours(s.cfg.EmbedHours, time.Now()); err != nil || !ok {
		return
	}
	s.index.mu.Lock()
	busy := s.index.running != "" || time.Now().Before(s.index.pause)
	s.index.mu.Unlock()
	if busy {
		return
	}
	done, total, failed, err := embed.Coverage(ctx, s.pool)
	if err != nil || total-done-failed <= 0 {
		return
	}
	s.runIndex(ctx, "all")
}

// runIndex starts one analysis run in the background; false when one is running.
func (s *Server) runIndex(ctx context.Context, mode string) bool {
	s.index.mu.Lock()
	defer s.index.mu.Unlock()
	if s.index.running != "" {
		return false
	}
	opt := embed.Options{PerSec: s.cfg.EmbedPerSec, Excerpt: s.cfg.EmbedExcerpt, IOTimeout: s.cfg.IOTimeout, MaxHung: s.cfg.MaxHung, Hours: s.cfg.EmbedHours}
	if mode == "test" {
		opt.Sample, opt.Limit, opt.Hours = true, 200, ""
	}
	if opt.PerSec <= 0 {
		opt.PerSec = 2
	}
	runCtx, cancel := context.WithCancel(ctx)
	start := time.Now()
	s.index.running, s.index.started, s.index.cancel = mode, start, cancel
	slog.Info("ai analysis started", "mode", mode, "perSec", opt.PerSec, "hours", opt.Hours)
	go func() {
		defer cancel()
		st, err := embed.NewIndexer(s.pool, s.emb, opt).Run(runCtx)
		res := &indexResult{Mode: mode, Started: start, Finished: time.Now(), Done: st.Done, Failed: st.Failed, MB: st.Bytes >> 20, Stopped: st.Stopped}
		if n := st.Done + st.Failed; n > 0 {
			res.PerTrack = (st.Wall / time.Duration(n)).Milliseconds()
		}
		s.index.mu.Lock()
		defer s.index.mu.Unlock()
		switch {
		case runCtx.Err() != nil:
			res.Stopped = "stopped by an admin"
		case err != nil:
			res.Error = err.Error()
			s.index.pause = time.Now().Add(15 * time.Minute) // embedder down, a scan running, ...: try again later
		case st.Stopped == embed.ErrShareHung.Error():
			s.index.pause = time.Now().Add(6 * time.Hour) // the share hangs: leave it alone for this night
		}
		slog.Info("ai analysis ended", "mode", mode, "done", st.Done, "failed", st.Failed, "MB", st.Bytes>>20, "stopped", res.Stopped, "err", res.Error)
		s.index.running, s.index.cancel, s.index.last = "", nil, res
	}()
	return true
}

// aiIndexStatus (GET /api/admin/ai/index, admin): what the analysis does and how far it is.
func (s *Server) aiIndexStatus(w http.ResponseWriter, r *http.Request) {
	res := map[string]any{"configured": s.emb != nil, "auto": s.cfg.EmbedAuto, "hours": s.cfg.EmbedHours,
		"perSec": s.cfg.EmbedPerSec, "model": embed.Model}
	if ok, err := embed.InHours(s.cfg.EmbedHours, time.Now()); err == nil {
		res["inHours"] = ok
	}
	if s.emb != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		if _, err := s.emb.Health(ctx); err != nil {
			res["embedderError"] = err.Error()
		}
		cancel()
		done, total, failed, err := embed.Coverage(r.Context(), s.pool)
		if err != nil {
			serverError(w, r, err)
			return
		}
		res["analysed"], res["total"], res["failed"] = done, total, failed
	}
	s.index.mu.Lock()
	res["running"] = s.index.running
	if s.index.running != "" {
		res["started"] = s.index.started
	}
	if s.index.last != nil {
		res["last"] = s.index.last
	}
	if time.Now().Before(s.index.pause) {
		res["pausedUntil"] = s.index.pause
	}
	s.index.mu.Unlock()
	writeJSON(w, 200, res)
}

// aiIndexAction (POST /api/admin/ai/index {action: start|stop|test}, admin).
func (s *Server) aiIndexAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	if readJSON(r, &req) != nil {
		fail(w, 400, "expected {action: start|stop|test}")
		return
	}
	if s.emb == nil {
		fail(w, http.StatusConflict, "ai search is off: set PAFS_EMBED_URL (the embedder service)")
		return
	}
	user := currentUser(r).Username
	switch req.Action {
	case "start", "stop":
		on := req.Action == "start"
		settingsMu.Lock()
		s.cfg.EmbedAuto = on
		err := s.storeSetting(r.Context(), "EMBED_AUTO", strconv.FormatBool(on), user)
		settingsMu.Unlock()
		if err != nil {
			serverError(w, r, err)
			return
		}
		s.index.mu.Lock()
		if !on && s.index.cancel != nil {
			s.index.cancel()
		}
		if on {
			s.index.pause = time.Time{} // a start by hand tries at once
		}
		s.index.mu.Unlock()
		slog.Info("ai analysis switched", "on", on, "user", user)
		if on {
			s.indexTick(scanCtx)
		}
	case "test":
		if !s.runIndex(scanCtx, "test") {
			fail(w, http.StatusConflict, "an analysis is running")
			return
		}
	default:
		fail(w, 400, "expected {action: start|stop|test}")
		return
	}
	s.aiIndexStatus(w, r)
}
