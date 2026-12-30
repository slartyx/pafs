package api

import (
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"plainaudiofs/internal/config"
)

func TestHostAllowed(t *testing.T) {
	allowed := []string{"music.example.org"}
	for host, want := range map[string]bool{
		"192.168.1.5:8080": true, "[fd00::1]:8080": true, "[::1]": true, "localhost:8080": true, "nas:8080": true, "NAS.local": true,
		"nas.lan.": true, "music.example.org": true, "Music.Example.org:443": true, "evil.example.com:8080": false, "local.example.com": false,
		"192.168.1.5.example.com": false, "music.example.org.evil.com": false,
	} {
		if got := hostAllowed(host, allowed); got != want {
			t.Errorf("%s: %v", host, got)
		}
	}
	if !hostAllowed("evil.example.com", []string{"*"}) {
		t.Error("* does not allow every host")
	}
}

func TestUnknownProxy(t *testing.T) {
	s := &Server{cfg: &config.Config{}}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "172.18.0.2:4000"
	if s.unknownProxy(r) || !s.castLocal(r) {
		t.Fatal("client in the network without a proxy")
	}
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	if !s.unknownProxy(r) || s.castLocal(r) {
		t.Fatal("a client behind an unknown proxy counts as local")
	}
	if !s.proxyWarned["172.18.0.2"] {
		t.Fatal("no warning")
	}
	s.cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}
	if s.unknownProxy(r) || s.castLocal(r) {
		t.Fatal("trusted proxy, client outside")
	}
	r.Header.Set("X-Forwarded-For", "192.168.1.9")
	if !s.castLocal(r) {
		t.Fatal("trusted proxy, client in the network")
	}
}

func TestLookupPanic(t *testing.T) {
	c := newCovers()
	call := c.lookup(1, func(int64) ([]byte, string, error) { panic("broken file") })
	<-call.done
	if call.err == nil || len(c.inflight) != 0 {
		t.Fatalf("err %v, inflight %d", call.err, len(c.inflight))
	}
	s := &Server{cfg: &config.Config{}}
	if err := s.withIOTimeout(func() error { panic("broken file") }); err == nil {
		t.Fatal("panic of a share access not reported")
	}
}

func TestOpenTrackSymlink(t *testing.T) {
	dir := t.TempDir()
	file, link := filepath.Join(dir, "a.mp3"), filepath.Join(dir, "b.mp3")
	os.WriteFile(file, []byte("x"), 0o600)
	s := &Server{cfg: &config.Config{}}
	f, err := s.openTrack(file)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.Symlink(file, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if f, err := s.openTrack(link); err == nil {
		f.Close()
		t.Fatal("symlink opened")
	}
	s.cfg.FollowSymlinks = true
	if f, err = s.openTrack(link); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestSubsonicLogPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix permissions")
	}
	s := &Server{cfg: &config.Config{CacheDir: t.TempDir()}}
	dir := filepath.Join(s.cfg.CacheDir, "subsonic-log")
	os.MkdirAll(dir, 0o755)
	s.ssKeepAnswer(httptest.NewRequest("GET", "/rest/ping", nil), "json", []byte("{}"))
	for p, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "ping.json"): 0o600} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s: %v", p, st.Mode().Perm())
		}
	}
}
