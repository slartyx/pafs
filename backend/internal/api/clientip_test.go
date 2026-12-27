package api

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"plainaudiofs/internal/config"
)

func TestClientIP(t *testing.T) {
	proxy := []netip.Prefix{netip.MustParsePrefix("10.1.2.0/24"), netip.MustParsePrefix("172.16.0.0/12")}
	cases := []struct {
		name, remote, xff string
		trusted           []netip.Prefix
		want              string
	}{
		{"no proxy configured: header ignored", "203.0.113.9:4000", "1.2.3.4", nil, "203.0.113.9"},
		{"direct client, header forged", "203.0.113.9:4000", "1.2.3.4", proxy, "203.0.113.9"},
		{"behind the proxy", "10.1.2.10:4000", "198.51.100.7", proxy, "198.51.100.7"},
		{"client forges a hop: rightmost untrusted wins", "10.1.2.10:4000", "1.2.3.4, 198.51.100.7", proxy, "198.51.100.7"},
		{"two proxies", "10.1.2.10:4000", "198.51.100.7, 172.17.0.2", proxy, "198.51.100.7"},
		{"proxy without header", "10.1.2.10:4000", "", proxy, "10.1.2.10"},
		{"ipv6 client", "10.1.2.10:4000", "2001:db8::1", proxy, "2001:db8::1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := clientIP(r, c.trusted); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestIsHTTPS(t *testing.T) {
	s := &Server{cfg: &config.Config{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.1.2.2/32")}}}
	req := func(remote, proto string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		return r
	}
	if !s.isHTTPS(req("10.1.2.2:5000", "https")) {
		t.Error("https via the trusted proxy must count as HTTPS")
	}
	if s.isHTTPS(req("10.1.2.50:5000", "https")) {
		t.Error("X-Forwarded-Proto from an untrusted client must be ignored")
	}
	if s.isHTTPS(req("10.1.2.2:5000", "http")) {
		t.Error("plain http via the proxy is not HTTPS")
	}
}
