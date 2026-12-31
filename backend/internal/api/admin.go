package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/scanner"
)

type meResponse struct {
	auth.User
	AuthMode  string `json:"authMode"`
	Prefs     Prefs  `json:"prefs"`
	Transcode bool   `json:"transcode"` // the server can transcode (ffmpeg found)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "expected {username, password}")
		return
	}
	tok, u, err := s.auth.Login(r.Context(), clientIP(r, s.cfg.TrustedProxies), req.Username, req.Password)
	switch {
	case errors.Is(err, auth.ErrThrottle):
		fail(w, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, auth.ErrInvalid):
		fail(w, http.StatusUnauthorized, err.Error())
		return
	case err != nil:
		serverError(w, r, err)
		return
	}
	s.setCookie(w, r, tok, s.auth.TTL())
	p, _ := s.prefs(r.Context(), u.ID)
	writeJSON(w, 200, meResponse{User: u, AuthMode: s.cfg.AuthMode, Prefs: p, Transcode: s.ffmpeg != nil})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.auth.Logout(r.Context(), c.Value)
	}
	s.setCookie(w, r, "", -time.Second)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	p, err := s.prefs(r.Context(), u.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, meResponse{User: u, AuthMode: s.cfg.AuthMode, Prefs: p, Transcode: s.ffmpeg != nil})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "expected {current, new}")
		return
	}
	u := currentUser(r)
	err := s.auth.ConfirmPassword(r.Context(), clientIP(r, s.cfg.TrustedProxies), u, req.Current)
	switch {
	case errors.Is(err, auth.ErrThrottle):
		fail(w, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, auth.ErrInvalid):
		fail(w, 403, "current password is wrong")
		return
	case err != nil:
		serverError(w, r, err)
		return
	}
	if err := s.auth.SetPassword(r.Context(), u.ID, req.New); err != nil {
		fail(w, 400, err.Error())
		return
	}
	// SetPassword ended all sessions; keep this browser logged in
	tok, err := s.auth.NewSession(r.Context(), u.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	s.setCookie(w, r, tok, s.auth.TTL())
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type ScanRun struct {
	ID         int64      `json:"id"`
	Mode       string     `json:"mode"`
	Libraries  *string    `json:"libraries"` // null = all libraries
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	Status     string     `json:"status"`
	Dirs       int64      `json:"dirs"`
	Files      int64      `json:"files"`
	Added      int64      `json:"added"`
	Updated    int64      `json:"updated"`
	Removed    int64      `json:"removed"`
	Errors     int64      `json:"errors"`
	Message    *string    `json:"message"`
}

func (s *Server) scanStatus(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `SELECT id, mode, libraries, started_at, finished_at, status, dirs_seen, files_seen,
		files_added, files_updated, files_removed, errors, message FROM scan_runs ORDER BY id DESC LIMIT 10`)
	if err != nil {
		serverError(w, r, err)
		return
	}
	runs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ScanRun, error) {
		var x ScanRun
		err := row.Scan(&x.ID, &x.Mode, &x.Libraries, &x.StartedAt, &x.FinishedAt, &x.Status, &x.Dirs, &x.Files, &x.Added,
			&x.Updated, &x.Removed, &x.Errors, &x.Message)
		return x, err
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	if runs == nil {
		runs = []ScanRun{}
	}
	cur := s.scanner.Status()
	if !cur.Running {
		// a scan in another process ("pafs scan") reports its progress to the database
		var st scanner.Status
		var started time.Time
		var phase, path *string
		var libs *string
		err := s.pool.QueryRow(r.Context(), `SELECT mode, libraries, started_at, phase, current_path, dirs_seen, files_seen, files_added,
				files_updated, files_removed, dirs_removed, errors
			FROM scan_runs WHERE status = 'running' AND updated_at > now() - interval '30 seconds'
			ORDER BY id DESC LIMIT 1`).Scan(&st.Mode, &libs, &started, &phase, &path, &st.Dirs, &st.Files, &st.Added,
			&st.Updated, &st.Removed, &st.DirsRemoved, &st.Errors)
		if err == nil {
			st.Running, st.StartedAt = true, &started
			if libs != nil {
				st.Libraries = *libs
			}
			if phase != nil {
				st.Phase = *phase
			}
			if path != nil {
				st.Current = *path
			}
			cur = st
		}
	}
	// problems of the newest scan: files and folders it could not read
	type problem struct {
		Path    string    `json:"path"`
		Message string    `json:"message"`
		At      time.Time `json:"at"`
	}
	problems := []problem{}
	if len(runs) > 0 {
		prow, err := s.pool.Query(r.Context(), `SELECT path, message, created_at FROM scan_problems WHERE scan_id = $1 ORDER BY id LIMIT 300`, runs[0].ID)
		if err == nil {
			if ps, err := pgx.CollectRows(prow, func(row pgx.CollectableRow) (problem, error) {
				var p problem
				err := row.Scan(&p.Path, &p.Message, &p.At)
				return p, err
			}); err == nil && ps != nil {
				problems = ps
			}
		}
	}
	writeJSON(w, 200, map[string]any{"current": cur, "runs": runs, "problems": problems})
}

// scanCtx outlives the request that started the scan; main cancels it on shutdown.
var scanCtx = context.Background()

func SetScanContext(ctx context.Context) { scanCtx = ctx }

func (s *Server) startScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode      string `json:"mode"`
		LibraryID *int   `json:"libraryId"` // only this library; missing = all
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "expected {mode: quick|full|complete, libraryId?}")
		return
	}
	mode := scanner.Quick
	switch scanner.Mode(req.Mode) {
	case scanner.Full, scanner.Complete:
		mode = scanner.Mode(req.Mode)
	}
	var libs []int
	if req.LibraryID != nil {
		var enabled bool
		err := s.pool.QueryRow(r.Context(), `SELECT enabled FROM libraries WHERE id = $1`, *req.LibraryID).Scan(&enabled)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !enabled) {
			fail(w, 404, "library not found or disabled")
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
		libs = []int{*req.LibraryID}
	}
	if err := s.scanner.Start(scanCtx, mode, libs...); err != nil {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, 202, map[string]string{"started": string(mode)})
}

// cancelScan stops the running scan: in this process directly, in another one ("pafs scan")
// through a flag it reads with its progress (within ~2 s).
func (s *Server) cancelScan(w http.ResponseWriter, r *http.Request) {
	if s.scanner.Status().Running {
		if err := s.scanner.Cancel(); err != nil {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, 202, map[string]bool{"stopping": true})
		return
	}
	var phase *string
	err := s.pool.QueryRow(r.Context(), `
		UPDATE scan_runs SET cancel_requested = true
		WHERE status = 'running' AND updated_at > now() - interval '30 seconds' RETURNING phase`).Scan(&phase)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fail(w, http.StatusConflict, "no scan is running")
	case err != nil:
		serverError(w, r, err)
	case phase != nil && *phase != "walking" && *phase != "starting":
		fail(w, http.StatusConflict, scanner.ErrFinishing.Error())
	default:
		writeJSON(w, 202, map[string]bool{"stopping": true})
	}
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.auth.ListUsers(r.Context())
	if err != nil {
		serverError(w, r, err)
		return
	}
	if users == nil {
		users = []auth.User{}
	}
	writeJSON(w, 200, users)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		IsAdmin  bool   `json:"isAdmin"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "expected {username, password, isAdmin}")
		return
	}
	u, err := s.auth.CreateUser(r.Context(), req.Username, req.Password, req.IsAdmin)
	if errors.Is(err, auth.ErrExists) {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, u)
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	var req struct {
		Password    *string `json:"password"`
		IsAdmin     *bool   `json:"isAdmin"`
		CanDownload *bool   `json:"canDownload"`
		LiftBan     bool    `json:"liftDownloadBan"`
	}
	if !ok || readJSON(r, &req) != nil {
		fail(w, 400, "expected {password?, isAdmin?, canDownload?, liftDownloadBan?}")
		return
	}
	if req.CanDownload != nil {
		if err := s.auth.SetCanDownload(r.Context(), id, *req.CanDownload); err != nil {
			fail(w, 404, err.Error())
			return
		}
	}
	if req.LiftBan {
		if err := s.auth.LiftDownloadBan(r.Context(), id); err != nil {
			fail(w, 404, err.Error())
			return
		}
	}
	if req.IsAdmin != nil {
		if !*req.IsAdmin && id == currentUser(r).ID {
			fail(w, 400, "you cannot remove your own admin role")
			return
		}
		if err := s.auth.SetAdmin(r.Context(), id, *req.IsAdmin); err != nil {
			fail(w, 404, err.Error())
			return
		}
	}
	if req.Password != nil {
		if err := s.auth.SetPassword(r.Context(), id, *req.Password); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	if id == currentUser(r).ID {
		fail(w, 400, "you cannot delete yourself")
		return
	}
	if err := s.auth.DeleteUser(r.Context(), id); err != nil {
		fail(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
