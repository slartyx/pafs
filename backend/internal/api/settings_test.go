package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"plainaudiofs/internal/api"
	"plainaudiofs/internal/auth"
	"plainaudiofs/internal/config"
	"plainaudiofs/internal/db"
)

// Server settings in the web UI: all listed, the live ones changed at once and kept (they win at
// the next start), the others refused; reset brings back the default; admins only.
func TestServerSettings(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	type setting struct {
		Key, Value, Source, Live string
		Secret                   bool
	}
	list := func() map[string]setting {
		var res struct{ Settings []setting }
		e.json("GET", "/api/admin/settings", nil, 200, &res)
		m := map[string]setting{}
		for _, s := range res.Settings {
			m[s.Key] = s
		}
		return m
	}
	e.cfg.CoverDiscogsToken = "secret-token"
	m := list()
	if m["DATABASE_URL"].Live != "" || m["DOWNLOAD_MAX_GB"].Live != "now" || m["SCAN_TAG_WORKERS"].Live != "next scan" {
		t.Fatalf("live flags: %+v %+v %+v", m["DATABASE_URL"], m["DOWNLOAD_MAX_GB"], m["SCAN_TAG_WORKERS"])
	}
	if s := m["COVER_DISCOGS_TOKEN"]; !s.Secret || s.Value != "set" {
		t.Fatalf("secret shown: %+v", s)
	}

	e.json("PUT", "/api/admin/settings/DOWNLOAD_MAX_GB", map[string]string{"value": "5"}, 200, nil)
	if e.cfg.DownloadMaxGB != 5 || list()["DOWNLOAD_MAX_GB"].Source != "ui" {
		t.Fatalf("set: %d %+v", e.cfg.DownloadMaxGB, list()["DOWNLOAD_MAX_GB"])
	}
	e.json("PUT", "/api/admin/settings/DOWNLOAD_MAX_GB", map[string]string{"value": "lots"}, 400, nil)
	e.json("PUT", "/api/admin/settings/DATABASE_URL", map[string]string{"value": "postgres://x"}, 400, nil)
	e.json("PUT", "/api/admin/settings/COVER_ONLINE", map[string]string{"value": "deezer,itunes"}, 200, nil)
	e.json("PUT", "/api/admin/settings/SCAN_INTERVAL_QUICK", map[string]string{"value": "2h"}, 200, nil)
	if len(e.cfg.CoverSources) != 2 || e.cfg.ScanIntervalQuick.Hours() != 2 {
		t.Fatalf("cover sources / interval: %v %v", e.cfg.CoverSources, e.cfg.ScanIntervalQuick)
	}

	// the next start: the stored values win over the environment
	fresh := &config.Config{DownloadMaxGB: 20}
	stored, err := db.ApplySettings(context.Background(), e.pool, fresh)
	if err != nil || fresh.DownloadMaxGB != 5 || len(fresh.CoverSources) != 2 || !stored["SCAN_INTERVAL_QUICK"] {
		t.Fatalf("apply at start: %v %d %v %v", err, fresh.DownloadMaxGB, fresh.CoverSources, stored)
	}

	// reset: the default again, no longer stored
	e.json("DELETE", "/api/admin/settings/DOWNLOAD_MAX_GB", nil, 200, nil)
	if e.cfg.DownloadMaxGB != 20 || list()["DOWNLOAD_MAX_GB"].Source == "ui" {
		t.Fatalf("reset: %d", e.cfg.DownloadMaxGB)
	}

	e.json("POST", "/api/admin/users", map[string]any{"username": "anna", "password": "anna-password", "isAdmin": false}, 201, nil)
	e.json("POST", "/api/auth/logout", nil, 200, nil)
	e.json("POST", "/api/auth/login", map[string]string{"username": "anna", "password": "anna-password"}, 200, nil)
	e.json("GET", "/api/admin/settings", nil, 403, nil)
	e.json("PUT", "/api/admin/settings/DOWNLOAD_MAX_GB", map[string]string{"value": "1"}, 403, nil)
}

// The test button of the API keys: the account / a hit when the key works, the service's error
// text when not; the typed value is tried, else the one in use.
func TestSettingKeyTest(t *testing.T) {
	e := setup(t)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/oauth/identity":
			if r.Header.Get("Authorization") != "Discogs token=good" {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"message": "You must authenticate to access this resource."}`)
				return
			}
			fmt.Fprint(w, `{"username": "someone"}`)
		case r.URL.Path == "/2.0/":
			if r.URL.Query().Get("api_key") != "good" {
				fmt.Fprint(w, `{"error": 10, "message": "Invalid API key - You must be granted a valid key by last.fm"}`)
				return
			}
			fmt.Fprint(w, `{"artist": {"name": "Kraftwerk"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(web.Close)
	e.cfg.CoverDiscogsURL, e.cfg.InfoLastFMURL, e.cfg.CoverDiscogsToken = web.URL, web.URL, "good"
	e.srv.Close()
	e.srv = httptest.NewServer(api.New(e.cfg, e.pool, auth.NewStore(e.pool, time.Hour), e.sc, nil).Handler())
	t.Cleanup(e.srv.Close)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	var res struct {
		OK      bool
		Message string
	}
	test := func(key, value string) {
		t.Helper()
		res.OK, res.Message = false, ""
		e.json("POST", "/api/admin/settings/"+key+"/test", map[string]string{"value": value}, 200, &res)
	}
	test("COVER_DISCOGS_TOKEN", "") // the token in use
	if !res.OK || !strings.Contains(res.Message, "someone") {
		t.Fatalf("discogs in use: %+v", res)
	}
	test("COVER_DISCOGS_TOKEN", "bad")
	if res.OK || !strings.Contains(res.Message, "401") || !strings.Contains(res.Message, "authenticate") {
		t.Fatalf("discogs bad: %+v", res)
	}
	test("LASTFM_KEY", "") // none set
	if res.OK || res.Message != "no key" {
		t.Fatalf("lastfm none: %+v", res)
	}
	test("LASTFM_KEY", "bad")
	if res.OK || !strings.Contains(res.Message, "Invalid API key") {
		t.Fatalf("lastfm bad: %+v", res)
	}
	test("LASTFM_KEY", "good")
	if !res.OK || !strings.Contains(res.Message, "Kraftwerk") {
		t.Fatalf("lastfm good: %+v", res)
	}
	e.json("POST", "/api/admin/settings/DOWNLOAD_MAX_GB/test", map[string]string{}, 400, nil)

	// the details reach the page
	var list struct {
		Settings []struct {
			Key, Details string
			Test         bool
		}
	}
	e.json("GET", "/api/admin/settings", nil, 200, &list)
	for _, s := range list.Settings {
		if s.Key == "LASTFM_KEY" && (!s.Test || s.Details == "") {
			t.Fatalf("lastfm entry: %+v", s)
		}
	}
}
