package config

import (
	"strings"
	"testing"
)

func TestParseCastDevices(t *testing.T) {
	got, err := ParseCastDevices(" wohnzimmer = 192.168.1.50 ; küche=192.168.1.51:8010;tv=[fd00::5];kodi=http://192.168.1.60:1593/description.xml")
	if err != nil {
		t.Fatal(err)
	}
	want := []CastDevice{{"wohnzimmer", "192.168.1.50:8009"}, {"küche", "192.168.1.51:8010"}, {"tv", "[fd00::5]:8009"},
		{"kodi", "http://192.168.1.60:1593/description.xml"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	for _, bad := range []string{"noaddr", "=1.2.3.4", "x=", "x=1.2.3.4:99999", "x=1.2.3.4:port", "x=http://"} {
		if _, err := ParseCastDevices(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCoverSources(t *testing.T) {
	for in, want := range map[string]string{
		"true": "musicbrainz,deezer,itunes,discogs", "1": "musicbrainz,deezer,itunes,discogs",
		"false": "", "off": "", " Deezer , musicbrainz,deezer": "deezer,musicbrainz",
	} {
		got, err := coverSources(in)
		if err != nil || strings.Join(got, ",") != want {
			t.Errorf("%q: got %q, %v, want %q", in, got, err, want)
		}
	}
	if _, err := coverSources("musicbrainz,google"); err == nil {
		t.Error("unknown source accepted")
	}
}

func TestParseCastBaseURL(t *testing.T) {
	if v, err := ParseCastBaseURL(" http://192.168.1.10:8080/ "); err != nil || v != "http://192.168.1.10:8080" {
		t.Fatalf("got %q, %v", v, err)
	}
	if v, err := ParseCastBaseURL(""); err != nil || v != "" {
		t.Fatalf("empty: %q, %v", v, err)
	}
	for _, bad := range []string{"192.168.1.10:8080", "ftp://x", "http://x/music", "http://"} {
		if _, err := ParseCastBaseURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
