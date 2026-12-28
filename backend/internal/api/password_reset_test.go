package api_test

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// A new password ends all access the old one gave: sessions, app password and signed links.
func TestPasswordReset(t *testing.T) {
	e := setup(t)
	e.cfg.Cast = true
	login := func(name, pw string) *env {
		t.Helper()
		jar, _ := cookiejar.New(nil)
		c := *e
		c.client = &http.Client{Jar: jar}
		c.json("POST", "/api/auth/login", map[string]string{"username": name, "password": pw}, 200, nil)
		return &c
	}
	admin := login("tester", "tester-password")
	var anna struct {
		ID int64 `json:"id"`
	}
	admin.json("POST", "/api/admin/users", map[string]any{"username": "anna", "password": "first-password"}, 201, &anna)

	status := func(path string) int { // without a cookie, like a cast device
		t.Helper()
		resp, err := http.Get(e.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	ping := func(name, pw string) bool {
		t.Helper()
		resp, err := http.Get(e.srv.URL + "/rest/ping?f=json&" + url.Values{"u": {name}, "p": {pw}}.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return strings.Contains(string(b), `"status":"ok"`)
	}
	var trackID int64
	if err := e.pool.QueryRow(t.Context(), `SELECT min(id) FROM tracks`).Scan(&trackID); err != nil {
		t.Fatal(err)
	}
	type access struct {
		c             *env
		app, url, cov string
	}
	grant := func(name, pw, app string) access {
		t.Helper()
		c := login(name, pw)
		c.json("PUT", "/api/me/subsonic", map[string]string{"password": app}, 200, nil)
		// the test releases have no picture; once that is known there is no cover link
		if _, err := e.pool.Exec(t.Context(), `UPDATE folders SET cover = NULL`); err != nil {
			t.Fatal(err)
		}
		var links []struct{ URL, Cover string }
		c.json("POST", "/api/cast/links", map[string]any{"tracks": []int64{trackID}}, 200, &links)
		if len(links) != 1 || links[0].Cover == "" {
			t.Fatalf("links: %+v", links)
		}
		return access{c, app, links[0].URL, links[0].Cover}
	}
	works := func(name string, a access, want bool) {
		t.Helper()
		if got := ping(name, a.app); got != want {
			t.Errorf("%s: app password works: %v, want %v", name, got, want)
		}
		if got := status(a.url) == 200; got != want {
			t.Errorf("%s: stream link works: %v, want %v", name, got, want)
		}
		if got := status(a.cov) != 401; got != want { // the test release has no picture: 404
			t.Errorf("%s: cover link works: %v, want %v", name, got, want)
		}
		resp := a.c.do("GET", "/api/auth/me", nil, nil)
		resp.Body.Close()
		if got := resp.StatusCode == 200; got != want {
			t.Errorf("%s: session works: %v, want %v", name, got, want)
		}
	}

	first, other := grant("anna", "first-password", "app password 1"), grant("tester", "tester-password", "app password 2")
	works("anna", first, true)
	admin.json("PATCH", "/api/admin/users/"+strconv.FormatInt(anna.ID, 10), map[string]any{"password": "second-password"}, 200, nil)
	works("anna", first, false)
	works("tester", other, true) // nobody else's

	// after it all can be set up again, and her own change ends it once more (this browser stays logged in)
	second := grant("anna", "second-password", "app password 3")
	works("anna", second, true)
	browser := login("anna", "second-password")
	browser.json("POST", "/api/auth/password", map[string]string{"current": "second-password", "new": "third-password"}, 200, nil)
	works("anna", second, false)
	browser.json("GET", "/api/auth/me", nil, 200, nil)
}

// Wrong app passwords lock out neither the web login of the same user nor the apps of others.
func TestLoginLockoutApart(t *testing.T) {
	e := setup(t)
	for range 6 {
		resp, err := http.Get(e.srv.URL + "/rest/ping?u=tester&p=wrong-one")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	bad := map[string]string{"username": "nobody", "password": "wrong-password"}
	for range 5 {
		e.json("POST", "/api/auth/login", bad, 401, nil)
	}
	e.json("POST", "/api/auth/login", bad, 429, nil)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
}
