package cover

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeWeb is MusicBrainz and the Cover Art Archive in one server.
func fakeWeb(t *testing.T, search func(q string) string, covers map[string][]byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/2/release/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.UserAgent(), "test-agent") {
			http.Error(w, "no user agent", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, search(r.URL.Query().Get("query")))
	})
	mux.HandleFunc("/release/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.Split(strings.TrimPrefix(r.URL.Path, "/release/"), "/")[0]
		img, ok := covers[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(img)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// newTestOnline asks only the test server; MusicBrainz alone unless other sources are given.
func newTestOnline(srv *httptest.Server, sources ...string) *Online {
	if len(sources) == 0 {
		sources = []string{"musicbrainz"}
	}
	o := NewOnline(sources, "test-agent/1 ( https://example.org )")
	o.MB, o.CAA, o.Deezer, o.ITunes, o.Discogs = srv.URL, srv.URL, srv.URL, srv.URL, srv.URL
	return o
}

func q(artist, title string) Query { return Query{Artist: artist, Title: title} }

func TestOnlineFind(t *testing.T) {
	var queries []string
	srv := fakeWeb(t, func(q string) string {
		queries = append(queries, q)
		return `{"releases":[
			{"id":"low","score":40,"title":"Wake Up"},
			{"id":"other","score":100,"title":"Something Else"},
			{"id":"nocover","score":98,"title":"Wake Up"},
			{"id":"good","score":95,"title":"Wake Up (Remastered)"}]}`
	}, map[string][]byte{"good": []byte("JPEGDATA"), "low": []byte("WRONG"), "other": []byte("WRONG")})
	o := newTestOnline(srv)
	data, id, err := o.Find(context.Background(), q("Cafu", "Wake_Up"))
	if err != nil || string(data) != "JPEGDATA" || id != "good" {
		t.Fatalf("Find: %q %q %v, want JPEGDATA from good (low score and other title skipped, nocover has no image)", data, id, err)
	}
	if want := `release:"Wake Up" AND artist:"Cafu"`; len(queries) != 1 || queries[0] != want {
		t.Fatalf("query %q, want %q", queries, want)
	}

	// compilations: no artist in the query; quotes cannot break out of the phrase
	queries = nil
	o.Find(context.Background(), q("", `Say "Hi" \ there`))
	if want := `release:"Say Hi there"`; len(queries) != 1 || queries[0] != want {
		t.Fatalf("query %q, want %q", queries, want)
	}
}

// The catalog number is asked first; a release without its own image gets the release group's.
func TestOnlineCatnoAndReleaseGroup(t *testing.T) {
	var queries []string
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/2/release/", func(w http.ResponseWriter, r *http.Request) {
		qs := r.URL.Query().Get("query")
		queries = append(queries, qs)
		if strings.HasPrefix(qs, "catno:") {
			fmt.Fprint(w, `{"releases":[
				{"id":"other-label","score":100,"title":"X","label-info":[{"catalog-number":"FAB 999"}]},
				{"id":"cd","score":100,"title":"fabric 101: Some DJ","release-group":{"id":"g1"},"label-info":[{"catalog-number":"FABRIC101"}]}]}`)
			return
		}
		fmt.Fprint(w, `{"releases":[]}`)
	})
	mux.HandleFunc("/release-group/g1/front-500", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("GROUP"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	data, ref, err := newTestOnline(srv).Find(context.Background(), Query{Artist: "Some_DJ", Title: "Fabric_101", Catno: "FABRIC101"})
	if err != nil || string(data) != "GROUP" || ref != "rg:g1" {
		t.Fatalf("Find: %q %q %v, want the release group cover", data, ref, err)
	}
	if want := `catno:"FABRIC101" AND artist:"Some DJ"`; len(queries) != 2 || queries[0] != want {
		t.Fatalf("queries %q, want %q first, then the title search", queries, want)
	}
}

// When MusicBrainz has nothing, Deezer, iTunes and Discogs are asked in the configured order; loose
// keyword hits (other title, other artist) and image links to unknown hosts are skipped.
func TestOnlineOtherSources(t *testing.T) {
	var asked []string
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/2/release/", func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, "musicbrainz")
		fmt.Fprint(w, `{"releases":[]}`)
	})
	mux.HandleFunc("/search/album", func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, "deezer:"+r.URL.Query().Get("q"))
		fmt.Fprintf(w, `{"data":[
			{"id":1,"title":"Wake Up","artist":{"name":"Somebody Else"},"cover_xl":"%[1]s/img/wrong"},
			{"id":2,"title":"Wake Up","artist":{"name":"Cafu"},"cover_xl":"http://localhost:1/img/foreign"},
			{"id":3,"title":"Wake Up (Deluxe)","artist":{"name":"Cafu"},"cover_xl":"%[1]s/img/deezer"}]}`, srv.URL)
	})
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, "itunes:"+r.URL.Query().Get("term"))
		fmt.Fprintf(w, `{"results":[{"collectionId":7,"collectionName":"Wake Up","artistName":"Cafu","artworkUrl100":"%s/img/100x100bb.jpg"}]}`, srv.URL)
	})
	mux.HandleFunc("/database/search", func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, "discogs:"+r.Header.Get("Authorization")+":"+r.URL.Query().Get("catno"))
		fmt.Fprintf(w, `{"results":[{"id":9,"title":"Cafu - Wake Up","catno":"ABC 1","cover_image":"%s/img/discogs"}]}`, srv.URL)
	})
	mux.HandleFunc("/img/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/none") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte(strings.TrimPrefix(r.URL.Path, "/img/")))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	data, ref, err := newTestOnline(srv, "musicbrainz", "deezer", "itunes").Find(context.Background(), q("Cafu", "Wake_Up"))
	if err != nil || string(data) != "deezer" || ref != "deezer:3" {
		t.Fatalf("deezer: %q %q %v, want the image of album 3", data, ref, err)
	}
	if len(asked) != 2 || asked[1] != `deezer:artist:"Cafu" album:"Wake Up"` {
		t.Fatalf("asked %q", asked)
	}

	asked = nil
	data, ref, err = newTestOnline(srv, "itunes").Find(context.Background(), q("Cafu", "Wake Up"))
	if err != nil || string(data) != "600x600bb.jpg" || ref != "itunes:7" {
		t.Fatalf("itunes: %q %q %v, want the 600 px artwork", data, ref, err)
	}

	// discogs only with a token, the token goes in the header
	asked = nil
	o := newTestOnline(srv, "discogs")
	if data, _, _ := o.Find(context.Background(), q("Cafu", "Wake Up")); data != nil || len(asked) != 0 {
		t.Fatalf("discogs without a token: %q, asked %q", data, asked)
	}
	o.DiscogsToken = "tok"
	data, ref, err = o.Find(context.Background(), Query{Artist: "Cafu", Title: "Wake Up", Catno: "ABC1"})
	if err != nil || string(data) != "discogs" || ref != "discogs:9" || len(asked) != 1 || asked[0] != "discogs:Discogs token=tok:ABC1" {
		t.Fatalf("discogs: %q %q %v, asked %q", data, ref, err, asked)
	}
}

// A source that cannot be asked does not stop the others; when nobody has the cover the failure is
// reported (worth another try later).
func TestOnlineSourceFailure(t *testing.T) {
	defer func(p time.Duration) { busyPause = p }(busyPause)
	busyPause = 10 * time.Millisecond
	var srv *httptest.Server
	found := true
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/2/release/", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "busy", 503) })
	mux.HandleFunc("/search/album", func(w http.ResponseWriter, r *http.Request) {
		if !found {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		fmt.Fprintf(w, `{"data":[{"id":3,"title":"B","artist":{"name":"A"},"cover_xl":"%s/img"}]}`, srv.URL)
	})
	mux.HandleFunc("/img", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("PNG"))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	o := newTestOnline(srv, "musicbrainz", "deezer")
	if data, _, err := o.Find(context.Background(), q("A", "B")); err != nil || string(data) != "PNG" {
		t.Fatalf("musicbrainz down, deezer has it: %q %v", data, err)
	}
	found = false
	if data, _, err := o.Find(context.Background(), q("A", "B")); data != nil || !errors.Is(err, ErrOnline) {
		t.Fatalf("musicbrainz down, deezer has nothing: %q %v, want ErrOnline", data, err)
	}
}

func TestSameTitle(t *testing.T) {
	for _, c := range []struct {
		found, asked string
		want         bool
	}{
		{"Homogenic", "Homogénic", true}, // MusicBrainz spells it without the accent
		{"DJ-Kicks: Djrum", "DJ-Kicks Djrum", true},
		{"Wake Up (Remastered)", "Wake Up", true},
		{"Something Else", "Wake Up", false},
		{"", "Wake Up", false},
		{"It", "Italy", false}, // short names must not match inside others
	} {
		if got := sameTitle(c.found, c.asked); got != c.want {
			t.Errorf("sameTitle(%q, %q) = %v, want %v", c.found, c.asked, got, c.want)
		}
	}
}

func TestOnlineNotFoundAndErrors(t *testing.T) {
	srv := fakeWeb(t, func(string) string { return `{"releases":[]}` }, nil)
	data, _, err := newTestOnline(srv).Find(context.Background(), q("A", "B"))
	if data != nil || err != nil {
		t.Fatalf("nothing found: %v %v, want nil, nil", data, err)
	}
	if d, _, err := newTestOnline(srv).Find(context.Background(), q("A", "  ")); d != nil || err != nil {
		t.Fatalf("empty title: %v %v", d, err)
	}

	defer func(p, g time.Duration) { busyPause, gaps["musicbrainz"] = p, g }(busyPause, gaps["musicbrainz"])
	busyPause, gaps["musicbrainz"] = 20*time.Millisecond, time.Millisecond
	var asked atomic.Int32
	var times []time.Time
	var mu sync.Mutex
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		http.Error(w, "busy", 503)
	}))
	defer down.Close()
	o := newTestOnline(down)
	if _, _, err := o.Find(context.Background(), q("A", "B")); !errors.Is(err, ErrOnline) || asked.Load() != busyTries {
		t.Fatalf("503: %v after %d requests, want ErrOnline (worth another try) after %d", err, asked.Load(), busyTries)
	}
	// the pauses double: 20, 40, 80, 160 ms
	for i := 1; i < len(times); i++ {
		if d, want := times[i].Sub(times[i-1]), busyPause<<(i-1); d < want-5*time.Millisecond {
			t.Errorf("pause %d: %v, want %v at least", i, d, want)
		}
	}
	// and hold the other requests to that API too
	start := time.Now()
	o.hold("musicbrainz", 100*time.Millisecond)
	if !o.wait(context.Background(), "musicbrainz") || time.Since(start) < 90*time.Millisecond {
		t.Errorf("a held API was asked after %v", time.Since(start))
	}

	// busy once, then an answer: found
	asked.Store(0)
	once := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			http.Error(w, "busy", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"labels":[{"id":"l1","name":"Label B","score":100}]}`)
	}))
	defer once.Close()
	if id, err := newTestOnline(once).findLabel(context.Background(), LabelQuery{Name: "Label B"}); err != nil || id != "l1" {
		t.Fatalf("busy once: %q %v", id, err)
	}
}

func TestOnlineRefusesForeignRedirect(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("EVIL"))
	}))
	defer evil.Close()
	// the archive answers with a redirect to another host: refused
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/2/release/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"releases":[{"id":"x","score":100,"title":"B"}]}`)
	})
	mux.HandleFunc("/release/", func(w http.ResponseWriter, r *http.Request) {
		// evil is on 127.0.0.1 like the fake web, so use another name for the same address
		http.Redirect(w, r, strings.Replace(evil.URL, "127.0.0.1", "localhost", 1)+"/x.jpg", http.StatusTemporaryRedirect)
	})
	web := httptest.NewServer(mux)
	defer web.Close()
	data, _, err := newTestOnline(web).Find(context.Background(), q("A", "B"))
	if data != nil || !errors.Is(err, ErrOnline) {
		t.Fatalf("foreign redirect: %q %v, want refused", data, err)
	}
}

func TestOnlineKeepsMusicBrainzRate(t *testing.T) {
	srv := fakeWeb(t, func(string) string { return `{"releases":[]}` }, nil)
	o := newTestOnline(srv)
	start := time.Now()
	for range 3 {
		o.Find(context.Background(), q("A", "B"))
	}
	if d := time.Since(start); d < 2*mbGap-100*time.Millisecond {
		t.Fatalf("3 searches took %v, want at least %v (1 request per second)", d, 2*mbGap)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := o.Find(ctx, q("A", "B")); err == nil {
		t.Fatal("a cancelled search waits for the rate limit and returns an error")
	}
}

// Discogs: the exact fields find nothing for a title written another way, the free text search
// does; its hit must still fit by artist (a namesake "(2)" counts) and title.
func TestOnlineDiscogsFreeText(t *testing.T) {
	var asked []string
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/database/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		asked = append(asked, q.Get("release_title")+"|"+q.Get("q"))
		if q.Get("q") == "" {
			fmt.Fprint(w, `{"results":[]}`)
			return
		}
		fmt.Fprintf(w, `{"results":[
			{"id":1,"title":"Jerry Abstract - Strike To The Body","cover_image":"%[1]s/img/wrong"},
			{"id":187189,"title":"Anders Ilar (2) - Hydro","cover_image":"%[1]s/img/hydro"}]}`, srv.URL)
	})
	mux.HandleFunc("/img/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte(r.URL.Path))
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	o := newTestOnline(srv, "discogs")
	o.DiscogsToken = "t"
	img, ref, err := o.Find(context.Background(), q("Anders Ilar", "Hydro"))
	if err != nil || string(img) != "/img/hydro" || ref != "discogs:187189" {
		t.Fatalf("found %q %q %v (asked %v)", img, ref, err, asked)
	}
	if len(asked) != 2 || asked[0] != "Hydro|" || asked[1] != "|Anders Ilar Hydro" {
		t.Fatalf("asked %v", asked)
	}
}
