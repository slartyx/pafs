package cover

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDiscogsText(t *testing.T) {
	in := "[b]Kompakt[/b] is a label from [url=https://example.com]Cologne[/url], run by [a=Wolfgang Voigt], [a=Rob Mitchell (7)] and [a123].\r\n\r\n" +
		"Sublabel of [l=Kompakt Schallplatten].\r\n\r\nContact: Werderstr. 15"
	want := "Kompakt is a label from Cologne, run by Wolfgang Voigt, Rob Mitchell and . Sublabel of Kompakt Schallplatten. Contact: Werderstr. 15"
	if got := discogsText(in); got != want {
		t.Fatalf("got %q", got)
	}
	if got := discogsName("Fabric (2)"); got != "Fabric" {
		t.Fatalf("namesake: %q", got)
	}
	if got := discogsName("Label (UK)"); got != "Label (UK)" {
		t.Fatalf("no number: %q", got)
	}
}

func TestLabelRank(t *testing.T) {
	for _, c := range []struct {
		found, want string
		rank        int
	}{
		{"Ninja Tune", "Ninja Tune", 0},
		{"Ninja Tune Records", "Ninja Tune", 2},
		{"Get Physical Music", "Get Physical", 2},
		{"Superstition", "Superstition Recordings", 1},
		{"Superstition Records", "Superstition Recordings", 2},
		{"Kompakt", "Kompakt Extra", -1},
		{"Fabric London", "Fabric", -1},
		{"Records", "Music", -1},
	} {
		if got := labelRank(c.found, c.want); got != c.rank {
			t.Errorf("labelRank(%q, %q) = %d, want %d", c.found, c.want, got, c.rank)
		}
	}
	if got := labelCore("Superstition Recordings"); got != "Superstition" {
		t.Errorf("core: %q", got)
	}
	for _, c := range [][3]string{{"2905", "SUPERSTITION", "SUPERSTITION 2905"}, {"ZEN195", "ZEN", "ZEN195"}, {"92", "WAP__WARP", "WAP 92"}, {"7", "", "7"}} {
		if got := catnoWithCode(c[0], c[1]); got != c[2] {
			t.Errorf("catnoWithCode(%q, %q) = %q", c[0], c[1], got)
		}
	}
}

// "Superstition Recordings" (folder Superstition_Recordings_(SUPERSTITION), catalog numbers "2905"):
// the catalog number is asked with the code, the name search finds "Superstition" before the namesake
// "Superstition Records", on Discogs too (numbered namesakes left out).
func TestFindLabelPrefersCore(t *testing.T) {
	var catno, labelQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		switch r.URL.Path {
		case "/ws/2/release/":
			catno = q.Get("query")
			fmt.Fprint(w, `{"releases":[]}`)
		case "/ws/2/label/":
			labelQuery = q.Get("query")
			fmt.Fprint(w, `{"labels":[{"id":"rec","name":"Superstition Records","score":100},{"id":"sup","name":"Superstition","score":90}]}`)
		case "/database/search":
			if q.Get("q") == "Superstition" {
				fmt.Fprint(w, `{"results":[{"id":3,"title":"Superstition Records (3)"},{"id":517,"title":"Superstition"}]}`)
				return
			}
			fmt.Fprint(w, `{"results":[{"id":991396,"title":"Superstition Records (3)"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	o := newTestOnline(srv)
	o.DiscogsToken = "token"
	q := LabelQuery{Name: "Superstition Recordings", Code: "SUPERSTITION", Catnos: []string{"2905"}}
	id, err := o.findLabel(context.Background(), q)
	if err != nil || id != "sup" {
		t.Fatalf("musicbrainz: %q %v", id, err)
	}
	if catno != `catno:"SUPERSTITION 2905"` || !strings.Contains(labelQuery, `label:"Superstition"`) {
		t.Fatalf("queries: %s / %s", catno, labelQuery)
	}
	if id := o.findDiscogsLabel(context.Background(), q.Name); id != "517" {
		t.Fatalf("discogs: %q", id)
	}
}

// The catalog numbers of a label go to MusicBrainz in one search; the exact catalog number decides.
func TestFindLabelCatnosInOneSearch(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		queries = append(queries, r.URL.Path+" "+r.URL.Query().Get("query"))
		fmt.Fprint(w, `{"releases":[{"score":40,"label-info":[{"catalog-number":"LFV3","label":{"id":"other","name":"Lebensfreude Records"}}]},
			{"score":38,"label-info":[{"catalog-number":"lfv32","label":{"id":"lf","name":"Lebensfreude Records"}}]}]}`)
	}))
	defer srv.Close()
	q := LabelQuery{Name: "Lebensfreude Records", Code: "LF", Catnos: []string{"LFDL45", "LFV32", "LFDL19", "LFDL1"}}
	if id, err := newTestOnline(srv).findLabel(context.Background(), q); err != nil || id != "lf" {
		t.Fatalf("%q %v", id, err)
	}
	if len(queries) != 1 || queries[0] != `/ws/2/release/ catno:"LFDL45" OR catno:"LFV32" OR catno:"LFDL19"` {
		t.Fatalf("queries: %q", queries)
	}
}

// MusicBrainz busy all the time: the lookup fails (worth another try) and still brings what Discogs
// knows by the name.
func TestLabelMusicBrainzBusy(t *testing.T) {
	defer func(p, g, d time.Duration) { busyPause, gaps["musicbrainz"], gaps["discogs"] = p, g, d }(busyPause, gaps["musicbrainz"], gaps["discogs"])
	busyPause, gaps["musicbrainz"], gaps["discogs"] = time.Millisecond, time.Millisecond, time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/database/search":
			fmt.Fprint(w, `{"results":[{"id":22970,"title":"Lebensfreude Records"}]}`)
		case "/labels/22970":
			fmt.Fprint(w, `{"name":"Lebensfreude Records","profile":"Minimal label from Berlin.","uri":"https://www.discogs.com/label/22970"}`)
		default:
			http.Error(w, "busy", 503)
		}
	}))
	defer srv.Close()
	o := newTestOnline(srv)
	o.DiscogsToken = "token"
	info, err := o.Label(context.Background(), LabelQuery{Name: "Lebensfreude Records", Catnos: []string{"LFV32"}})
	if !errors.Is(err, ErrOnline) || info == nil || info.Summary == nil || info.Summary.Text != "Minimal label from Berlin." {
		t.Fatalf("musicbrainz busy: %+v %v", info, err)
	}
	o.DiscogsToken = ""
	if info, err := o.Label(context.Background(), LabelQuery{Name: "Lebensfreude Records"}); !errors.Is(err, ErrOnline) || info != nil {
		t.Fatalf("musicbrainz busy, no discogs token: %+v %v", info, err)
	}
}
