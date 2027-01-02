package api

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/version"
)

// settings > system & statistics: library totals for everybody, server internals for admins.
// The totals come from library_stats, which every scan rewrites, so this stays a few small
// queries however big the collection is.

type LibraryStats struct {
	ID         int        `json:"id"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"` // "music" or "audiobook" ("" in the totals)
	Dirs       int64      `json:"dirs"`
	Releases   int64      `json:"releases"`
	Tracks     int64      `json:"tracks"`
	DurationMs int64      `json:"durationMs"`
	SizeBytes  int64      `json:"sizeBytes"`
	UpdatedAt  *time.Time `json:"updatedAt"`
}

type SystemInfo struct {
	StartedAt   time.Time  `json:"startedAt"`
	UptimeSec   int64      `json:"uptimeSec"`
	Transcoder  string     `json:"transcoder"` // "ffmpeg 6.1.1", "" = not available
	DBSizeBytes int64      `json:"dbSizeBytes"`
	LastScan    *time.Time `json:"lastScan"`
}

type SystemResponse struct {
	Version   string         `json:"version"`
	Source    string         `json:"source"`
	Libraries []LibraryStats `json:"libraries"`
	Totals    LibraryStats   `json:"totals"`
	System    *SystemInfo    `json:"system,omitempty"` // admins only
}

// statsRetry: library_stats is filled on demand (after the update, for a new library) at most this often.
const statsRetry = time.Minute

func (s *Server) libraryStats(ctx context.Context) ([]LibraryStats, error) {
	read := func() ([]LibraryStats, bool, error) {
		rows, err := s.pool.Query(ctx, `
			SELECT l.id, l.name, l.kind, coalesce(st.dirs, 0), coalesce(st.releases, 0), coalesce(st.tracks, 0),
				coalesce(st.duration_ms, 0), coalesce(st.size_bytes, 0), st.updated_at
			FROM libraries l LEFT JOIN library_stats st ON st.library_id = l.id
			WHERE l.enabled ORDER BY l.position, l.id`)
		if err != nil {
			return nil, false, err
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[LibraryStats])
		missing := false
		for _, l := range list {
			missing = missing || l.UpdatedAt == nil
		}
		return list, missing, err
	}
	list, missing, err := read()
	if err != nil || !missing {
		return list, err
	}
	// no totals yet (first start after the update, a library never scanned): count once
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	if time.Since(s.statsTry) < statsRetry {
		return list, nil
	}
	s.statsTry = time.Now()
	if err := s.scanner.RefreshStats(ctx); err != nil {
		return nil, err
	}
	// counted in the middle of a scan: older than that scan, so they are not taken for its result when it dies
	if _, err := s.pool.Exec(ctx, `UPDATE library_stats st SET updated_at = r.started_at - interval '1 second'
		FROM scan_runs r WHERE r.status = 'running' AND st.updated_at >= r.started_at`); err != nil {
		return nil, err
	}
	list, _, err = read()
	return list, err
}

func (s *Server) system(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	libs, err := s.libraryStats(ctx)
	if err != nil {
		serverError(w, r, err)
		return
	}
	resp := SystemResponse{Version: version.String(), Source: s.cfg.SourceURL, Libraries: libs}
	if resp.Source == "" {
		resp.Source = version.Source
	}
	if resp.Libraries == nil {
		resp.Libraries = []LibraryStats{}
	}
	for _, l := range libs {
		t := &resp.Totals
		t.ID++ // number of libraries
		t.Dirs += l.Dirs
		t.Releases += l.Releases
		t.Tracks += l.Tracks
		t.DurationMs += l.DurationMs
		t.SizeBytes += l.SizeBytes
		if l.UpdatedAt != nil && (t.UpdatedAt == nil || l.UpdatedAt.After(*t.UpdatedAt)) {
			t.UpdatedAt = l.UpdatedAt
		}
	}
	resp.Totals.Name = "total"
	if currentUser(r).IsAdmin {
		info := &SystemInfo{StartedAt: s.started, UptimeSec: int64(time.Since(s.started).Seconds())}
		if s.ffmpeg != nil {
			info.Transcoder = s.ffmpeg.Version
		}
		if err := s.pool.QueryRow(ctx, `SELECT pg_database_size(current_database()),
			(SELECT max(finished_at) FROM scan_runs WHERE status = 'done')`).Scan(&info.DBSizeBytes, &info.LastScan); err != nil {
			serverError(w, r, err)
			return
		}
		resp.System = info
	}
	writeJSON(w, 200, resp)
}
