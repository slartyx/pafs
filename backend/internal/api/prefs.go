package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
)

// Prefs are the per-user settings stored in users.prefs. The browser keeps a copy in
// localStorage (theme before the first paint, quality per device); these values follow the user
// to new devices.
type Prefs struct {
	Theme     string `json:"theme,omitempty"`     // one of Themes
	DarkTheme string `json:"darkTheme,omitempty"` // last dark theme, for the quick light/dark switch
	Quality   string `json:"quality,omitempty"`   // one of Qualities: what a new browser starts with
}

var (
	DarkThemes = []string{"terminal-dark", "oled-black", "nord-slate", "phosphor-amber", "tokyo-night", "gruvbox-dark",
		"dracula-violet", "solarized-dark", "vinyl-crimson", "synthwave", "phosphor-green", "espresso"}
	Themes    = append([]string{"paper-light", "solarized-light", "snow-light"}, DarkThemes...)
	Qualities = []string{"original", "auto", "opus192", "opus128", "opus64", "mp3192"}
)

func (s *Server) prefs(ctx context.Context, userID int64) (Prefs, error) {
	var raw []byte
	var p Prefs
	if err := s.pool.QueryRow(ctx, `SELECT prefs FROM users WHERE id = $1`, userID).Scan(&raw); err != nil {
		return p, err
	}
	json.Unmarshal(raw, &p) // a broken value counts as empty
	return p, nil
}

// putPrefs changes the fields given; an empty string removes one.
func (s *Server) putPrefs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Theme     *string `json:"theme"`
		DarkTheme *string `json:"darkTheme"`
		Quality   *string `json:"quality"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "expected {theme, darkTheme, quality}")
		return
	}
	u := currentUser(r)
	p, err := s.prefs(r.Context(), u.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	set := func(dst *string, v *string, allowed []string, name string) bool {
		if v == nil {
			return true
		}
		if *v != "" && !slices.Contains(allowed, *v) {
			fail(w, 400, "unknown "+name+" "+*v)
			return false
		}
		*dst = *v
		return true
	}
	if !set(&p.Theme, req.Theme, Themes, "theme") || !set(&p.DarkTheme, req.DarkTheme, DarkThemes, "dark theme") ||
		!set(&p.Quality, req.Quality, Qualities, "quality") {
		return
	}
	raw, _ := json.Marshal(p)
	if _, err := s.pool.Exec(r.Context(), `UPDATE users SET prefs = $2 WHERE id = $1`, u.ID, raw); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}
