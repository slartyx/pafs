package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"plainaudiofs/internal/config"
)

// The server settings page of the admin (settings > server): every setting with its value and
// source; the ones that work without a restart can be changed and are kept in server_settings.

var settingsMu sync.Mutex // one change at a time

type settingsList struct {
	Settings []config.Setting `json:"settings"`
}

// serverSettings (GET /api/admin/settings, admin).
func (s *Server) serverSettings(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `SELECT key FROM server_settings`)
	if err != nil {
		serverError(w, r, err)
		return
	}
	stored := map[string]bool{}
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			stored[k] = true
		}
	}
	rows.Close()
	settingsMu.Lock()
	list := config.Settings(s.cfg, stored)
	settingsMu.Unlock()
	writeJSON(w, 200, settingsList{list})
}

// setServerSetting (PUT /api/admin/settings/{key} {value}, admin): changes a setting now and keeps
// it; DELETE gives it back the value of the environment (or the default).
func (s *Server) setServerSetting(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !config.Editable(key) {
		fail(w, 400, key+" cannot be changed here (environment only)")
		return
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	if r.Method == http.MethodDelete {
		if err := s.cfg.Reset(key); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if _, err := s.pool.Exec(r.Context(), `DELETE FROM server_settings WHERE key = $1`, key); err != nil {
			serverError(w, r, err)
			return
		}
	} else {
		var req struct {
			Value string `json:"value"`
		}
		if err := readJSON(r, &req); err != nil {
			fail(w, 400, "expected {value}")
			return
		}
		if err := s.cfg.Set(key, req.Value); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if err := s.storeSetting(r.Context(), key, req.Value, currentUser(r).Username); err != nil {
			serverError(w, r, err)
			return
		}
	}
	s.online.Configure(s.cfg.CoverSources, s.cfg.CoverDiscogsToken, s.cfg.InfoLastFMKey)
	slog.Info("server setting changed", "key", key, "reset", r.Method == http.MethodDelete, "user", currentUser(r).Username)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// storeSetting keeps a changed setting (it wins over the environment from now on).
func (s *Server) storeSetting(ctx context.Context, key, value, user string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO server_settings (key, value, updated_by) VALUES ($1, $2, $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`,
		key, value, user)
	return err
}

// testServerSetting (POST /api/admin/settings/{key}/test {value?}, admin): tries an API key with
// its service – the typed value, else the one in use. {ok, message}: the account / a hit, or the
// error of the service.
func (s *Server) testServerSetting(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Value string `json:"value"`
	}
	readJSON(r, &req)
	key := r.PathValue("key")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var msg string
	var err error
	switch key {
	case "COVER_DISCOGS_TOKEN":
		v := req.Value
		if v == "" {
			v = s.cfg.CoverDiscogsToken
		}
		msg, err = s.online.TestDiscogs(ctx, v)
	case "LASTFM_KEY":
		v := req.Value
		if v == "" {
			v = s.cfg.InfoLastFMKey
		}
		msg, err = s.online.TestLastFM(ctx, v)
	default:
		fail(w, 400, key+" has no test")
		return
	}
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
}
