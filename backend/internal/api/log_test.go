package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Stream tokens travel in the query string: the request log must never contain it.
func TestLogRequestsHidesQuery(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	h := logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }), nil)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/stream/1?st=secret-token", nil))
	if !strings.Contains(buf.String(), "/api/stream/1") {
		t.Fatalf("request not logged: %q", buf.String())
	}
	if strings.Contains(buf.String(), "secret-token") {
		t.Fatalf("token in the log: %q", buf.String())
	}
}

func TestLogRequestsAppCalls(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	on := true
	h := logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/missing" {
			w.WriteHeader(404)
		}
	}), func() bool { return on })
	do := func(path, agent string) {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("User-Agent", agent)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	do("/auth/login", "okhttp/4.12")       // an app outside /rest/: logged
	do("/api/missing", "Mozilla/5.0")      // 4xx: logged
	do("/rest/ping", "okhttp/4.12")        // /rest/ ok: logged by the subsonic handler, not here
	do("/api/folders", "Mozilla/5.0 (UI)") // the web UI: quiet
	out := buf.String()
	if !strings.Contains(out, "path=/auth/login") || !strings.Contains(out, "path=/api/missing") ||
		strings.Contains(out, "/rest/ping") || strings.Contains(out, "/api/folders") {
		t.Fatalf("log: %s", out)
	}
	buf.Reset()
	on = false
	do("/auth/login", "okhttp/4.12")
	if buf.Len() != 0 {
		t.Fatalf("logged while off: %s", buf.String())
	}
}
