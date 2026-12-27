package api

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plainaudiofs/internal/config"
)

func TestSubsonicQuality(t *testing.T) {
	for _, c := range []struct {
		format    string
		max       int
		src       string
		kbps      int
		transcode bool
		want      string
	}{
		{"", 0, "flac", 900, true, ""},          // no limit: the original
		{"raw", 128, "flac", 900, true, ""},     // asked for the original
		{"", 320, "mp3", 320, true, ""},         // within the limit
		{"", 320, "flac", 900, true, "opus192"}, // over it: the largest profile within
		{"", 160, "mp3", 320, true, "opus128"},
		{"", 96, "mp3", 320, true, "opus64"},
		{"", 32, "mp3", 320, true, "opus64"},
		{"mp3", 0, "flac", 900, true, "mp3192"},
		{"mp3", 0, "mp3", 320, true, ""},
		{"opus", 0, "flac", 900, true, "opus192"},
		{"", 128, "flac", 900, false, ""}, // no ffmpeg
	} {
		if got := ssQuality(c.format, c.max, c.src, c.kbps, c.transcode); got != c.want {
			t.Errorf("ssQuality(%q, %d, %s %d) = %q, want %q", c.format, c.max, c.src, c.kbps, got, c.want)
		}
	}
}

func TestSsLogCallHidesCredentials(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	r := httptest.NewRequest("GET", "/rest/savePlayQueue?u=anna&p=secret&t=tokXYZ&s=salt&apiKey=k&c=NaviBeat&v=1.16.1&f=json&id=t1&id=t2&current=t2&position=61000", nil)
	if err := r.ParseForm(); err != nil {
		t.Fatal(err)
	}
	ssLogCall(r, "savePlayQueue", "anna", time.Now())
	out := buf.String()
	for _, want := range []string{"method=savePlayQueue", "app=NaviBeat", `params="current=t2 id=t1 id=t2 position=61000"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	for _, bad := range []string{"secret", "tokXYZ", "salt", "apiKey"} {
		if strings.Contains(out, bad) {
			t.Errorf("credential %q logged: %s", bad, out)
		}
	}
}

func TestSsWriteKeepsAnswer(t *testing.T) {
	dir := t.TempDir()
	s := &Server{cfg: &config.Config{CacheDir: dir, SubsonicLog: true}}
	for _, c := range []struct{ url, file, want string }{
		{"/rest/ping.view?f=json&c=NaviBeat", "ping.json", `"subsonic-response"`},
		{"/rest/ping", "ping.xml", "<subsonic-response"},
		{"/rest/..%2F..%2Fx", "", ""}, // no file outside the dir
	} {
		r := httptest.NewRequest("GET", c.url, nil)
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		s.ssWrite(w, r, &ssResponse{})
		if c.file == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "subsonic-log", c.file))
		if err != nil || !strings.Contains(string(b), c.want) || w.Body.String() != string(b) {
			t.Fatalf("%s: kept %q (%v), sent %q", c.url, b, err, w.Body.String())
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Fatalf("files outside subsonic-log: %v", es)
	}
	// off: nothing kept
	off := &Server{cfg: &config.Config{CacheDir: t.TempDir()}}
	r := httptest.NewRequest("GET", "/rest/ping", nil)
	off.ssWrite(httptest.NewRecorder(), r, &ssResponse{})
	if es, _ := os.ReadDir(off.cfg.CacheDir); len(es) != 0 {
		t.Fatalf("kept while off: %v", es)
	}
}

func TestSsPageArtistsLarger(t *testing.T) {
	r := httptest.NewRequest("GET", "/rest/search3?artistCount=5000&songCount=5000&songOffset=-3", nil)
	if err := r.ParseForm(); err != nil {
		t.Fatal(err)
	}
	if n, _ := ssPageMax(r, "artistCount", "artistOffset", 20, ssMaxArtistPage); n != 5000 {
		t.Fatalf("artists: %d", n)
	}
	if n, off := ssPage(r, "songCount", "songOffset", 20); n != ssMaxPage || off != 0 {
		t.Fatalf("songs: %d %d", n, off)
	}
}

func TestMergeGenres(t *testing.T) {
	got := mergeGenres([]ssGenre{
		{Value: "acid", AlbumCount: 1, SongCount: 10},
		{Value: "Acid", AlbumCount: 5, SongCount: 50},
		{Value: " Acid  ", AlbumCount: 2, SongCount: 20},
		{Value: "Ambient", AlbumCount: 3, SongCount: 30},
		{Value: "  ", AlbumCount: 9, SongCount: 9},
	})
	want := []ssGenre{{Value: "Acid", AlbumCount: 8, SongCount: 80}, {Value: "Ambient", AlbumCount: 3, SongCount: 30}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %+v", got)
	}
}
