package api_test

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

type ssAlbumT struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Artist    string    `json:"artist"`
	ArtistID  string    `json:"artistId"`
	SongCount int       `json:"songCount"`
	Year      int       `json:"year"`
	Starred   string    `json:"starred"`
	Song      []ssChild `json:"song"`
}

type ssLib struct {
	Status string `json:"status"`
	Error  *struct {
		Code int `json:"code"`
	} `json:"error"`
	Artists struct {
		Index []struct {
			Name   string `json:"name"`
			Artist []struct {
				ID         string   `json:"id"`
				Name       string   `json:"name"`
				AlbumCount int      `json:"albumCount"`
				SortName   string   `json:"sortName"`
				Roles      []string `json:"roles"`
				ImageURL   string   `json:"artistImageUrl"`
			} `json:"artist"`
		} `json:"index"`
	} `json:"artists"`
	Artist struct {
		Name     string     `json:"name"`
		CoverArt string     `json:"coverArt"`
		Starred  string     `json:"starred"`
		ImageURL string     `json:"artistImageUrl"`
		Album    []ssAlbumT `json:"album"`
	} `json:"artist"`
	Album       ssAlbumT `json:"album"`
	Song        ssChild  `json:"song"`
	ArtistInfo2 *struct {
		Biography     *string           `json:"biography"`
		MediumImage   string            `json:"mediumImageUrl"`
		SimilarArtist []json.RawMessage `json:"similarArtist"`
	} `json:"artistInfo2"`
	TopSongs *struct {
		Song []ssChild `json:"song"`
	} `json:"topSongs"`
	AlbumList2 struct {
		Album []ssAlbumT `json:"album"`
	} `json:"albumList2"`
	AlbumList struct {
		Album []ssChild `json:"album"`
	} `json:"albumList"`
	Genres struct {
		Genre []struct {
			Value      string `json:"value"`
			SongCount  int    `json:"songCount"`
			AlbumCount int    `json:"albumCount"`
		} `json:"genre"`
	} `json:"genres"`
	SongsByGenre struct {
		Song []ssChild `json:"song"`
	} `json:"songsByGenre"`
	SearchResult3 struct {
		Artist []struct{ Name string } `json:"artist"`
		Album  []ssAlbumT              `json:"album"`
		Song   []ssChild               `json:"song"`
	} `json:"searchResult3"`
	SearchResult2 struct {
		Album []ssChild `json:"album"`
		Song  []ssChild `json:"song"`
	} `json:"searchResult2"`
	Starred2 struct {
		Artist []struct {
			ID      string `json:"id"`
			Starred string `json:"starred"`
		} `json:"artist"`
		Album []ssAlbumT `json:"album"`
		Song  []ssChild  `json:"song"`
	} `json:"starred2"`
	PlayQueue *struct {
		Current   string    `json:"current"`
		Position  int64     `json:"position"`
		Username  string    `json:"username"`
		ChangedBy string    `json:"changedBy"`
		Entry     []ssChild `json:"entry"`
	} `json:"playQueue"`
	NowPlaying struct {
		Entry []struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			PlayerName string `json:"playerName"`
		} `json:"entry"`
	} `json:"nowPlaying"`
	Starred struct {
		Album []ssChild `json:"album"`
	} `json:"starred"`
	Playlists struct {
		Playlist []struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			Comment   string `json:"comment"`
			SongCount int    `json:"songCount"`
		} `json:"playlist"`
	} `json:"playlists"`
	Playlist struct {
		ID        string    `json:"id"`
		Name      string    `json:"name"`
		SongCount int       `json:"songCount"`
		Entry     []ssChild `json:"entry"`
	} `json:"playlist"`
}

// The tag based views: artists, albums (= release dirs), lists, genres, search (also the full
// sync), favorites and playlists.
func TestSubsonicLibrary(t *testing.T) {
	e := genSetup(t)
	ctx := context.Background()
	e.json("PUT", "/api/me/subsonic", map[string]string{"password": "my phone pw 1"}, 200, nil)
	sum := md5.Sum([]byte("my phone pw 1" + "s4lt"))
	call := func(method string, kv ...string) ssLib {
		t.Helper()
		p := url.Values{"u": {"tester"}, "t": {hex.EncodeToString(sum[:])}, "s": {"s4lt"}, "f": {"json"}}
		for i := 0; i+1 < len(kv); i += 2 {
			p.Add(kv[i], kv[i+1])
		}
		resp, err := http.Get(e.srv.URL + "/rest/" + method + "?" + p.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]ssLib
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		r := out["subsonic-response"]
		if r.Status != "ok" {
			t.Fatalf("%s %v: %+v", method, kv, r.Error)
		}
		return r
	}
	var releases, tracks int
	e.pool.QueryRow(ctx, `SELECT count(*), sum(rel_tracks) FROM folders WHERE is_release`).Scan(&releases, &tracks)

	// artists by letter, an artist with its albums
	var kraftwerk string
	for _, ix := range call("getArtists").Artists.Index {
		for _, a := range ix.Artist {
			if a.Name == "Kraftwerk" {
				kraftwerk = a.ID
				if ix.Name != "K" || a.AlbumCount != 1 || a.SortName != "Kraftwerk" || len(a.Roles) == 0 {
					t.Fatalf("Kraftwerk: index %q, %d albums", ix.Name, a.AlbumCount)
				}
			}
		}
	}
	if kraftwerk == "" || kraftwerk[0] != 'a' {
		t.Fatalf("no artist Kraftwerk (%q)", kraftwerk)
	}
	ar := call("getArtist", "id", kraftwerk).Artist
	if ar.Name != "Kraftwerk" || len(ar.Album) != 1 || ar.Album[0].Name != "Mensch Maschine" || ar.Album[0].Year != 1978 {
		t.Fatalf("artist: %+v", ar)
	}
	// an album: the release dir with its tracks in album order across the disc dirs
	al := call("getAlbum", "id", ar.Album[0].ID).Album
	if al.SongCount != 3 || len(al.Song) != 3 || al.ArtistID != kraftwerk || !strings.HasSuffix(al.Song[0].Path, "CD1/101-kraftwerk-die_roboter.mp3") ||
		!strings.HasSuffix(al.Song[2].Path, "CD2/201-kraftwerk-das_model.mp3") || al.Song[0].AlbumID != al.ID ||
		al.Song[2].ArtistID != kraftwerk { // disc dir: the artist of the release
		t.Fatalf("album: %+v", al)
	}
	if s := call("getSong", "id", al.Song[1].ID).Song; s.ID != al.Song[1].ID || s.AlbumID != al.ID || s.ArtistID != kraftwerk {
		t.Fatalf("song: %+v", s)
	}

	// album lists: every type, paged
	for _, typ := range []string{"random", "newest", "alphabeticalByName", "alphabeticalByArtist"} {
		seen := map[string]bool{}
		for off := 0; off < releases; off += 3 {
			for _, a := range call("getAlbumList2", "type", typ, "size", "3", "offset", itoa(off)).AlbumList2.Album {
				seen[a.ID] = true
			}
		}
		if typ != "random" && len(seen) != releases {
			t.Fatalf("%s: %d of %d albums when paged", typ, len(seen), releases)
		}
	}
	if l := call("getAlbumList2", "type", "byYear", "fromYear", "1970", "toYear", "1990").AlbumList2.Album; len(l) != 1 || l[0].Name != "Mensch Maschine" {
		t.Fatalf("byYear: %+v", l)
	}
	if l := call("getAlbumList2", "type", "byGenre", "genre", "Techno").AlbumList2.Album; len(l) != 1 {
		t.Fatalf("byGenre: %+v", l)
	}
	if l := call("getAlbumList", "type", "newest", "size", "500").AlbumList.Album; len(l) != releases || !l[0].IsDir {
		t.Fatalf("albumList: %d", len(l))
	}
	// played: frequent / recent
	call("scrobble", "id", al.Song[0].ID)
	if l := call("getAlbumList2", "type", "frequent").AlbumList2.Album; len(l) != 1 || l[0].ID != al.ID {
		t.Fatalf("frequent: %+v", l)
	}
	if l := call("getAlbumList2", "type", "recent").AlbumList2.Album; len(l) != 1 || l[0].ID != al.ID {
		t.Fatalf("recent: %+v", l)
	}

	// genres, songs by genre
	g := call("getGenres").Genres.Genre
	if len(g) != 1 || g[0].Value != "Techno" || g[0].AlbumCount != 1 || g[0].SongCount != 1 {
		t.Fatalf("genres: %+v", g)
	}
	if s := call("getSongsByGenre", "genre", "Techno", "count", "10").SongsByGenre.Song; len(s) != 1 {
		t.Fatalf("songs by genre: %+v", s)
	}
	// genres that differ only in case or spaces are one genre for the apps (NaviBeat fails on twins)
	var twin int64
	var twinGenre *string
	if err := e.pool.QueryRow(ctx, `SELECT id, genre FROM folders WHERE is_release AND genre IS DISTINCT FROM 'Techno'
		AND rel_tracks > 0 ORDER BY id LIMIT 1`).Scan(&twin, &twinGenre); err != nil {
		t.Fatal(err)
	}
	e.pool.Exec(ctx, `UPDATE folders SET genre = ' techno ' WHERE id = $1`, twin)
	if g := call("getGenres").Genres.Genre; len(g) != 1 || !strings.EqualFold(g[0].Value, "Techno") || g[0].AlbumCount != 2 {
		t.Fatalf("genre twins: %+v", g)
	}
	if l := call("getAlbumList2", "type", "byGenre", "genre", "TECHNO").AlbumList2.Album; len(l) != 2 {
		t.Fatalf("byGenre of twins: %d", len(l))
	}
	if s := call("getSongsByGenre", "genre", "techno", "count", "100").SongsByGenre.Song; len(s) < 2 {
		t.Fatalf("songs by genre of twins: %d", len(s))
	}
	e.pool.Exec(ctx, `UPDATE folders SET genre = $2 WHERE id = $1`, twin, twinGenre)

	// search: by text, and the full sync with an empty query paged by id
	sr := call("search3", "query", "kraftwerk").SearchResult3
	if len(sr.Artist) != 1 || len(sr.Album) != 1 || len(sr.Song) != 3 {
		t.Fatalf("search3: %+v", sr)
	}
	all := map[string]bool{}
	for off := 0; ; off += 4 {
		r := call("search3", "query", `""`, "songCount", "4", "songOffset", itoa(off), "albumCount", "0", "artistCount", "0").SearchResult3
		for _, s := range r.Song {
			all[s.ID] = true
		}
		if len(r.Song) < 4 {
			break
		}
	}
	if len(all) != tracks {
		t.Fatalf("full sync: %d of %d tracks", len(all), tracks)
	}
	if s2 := call("search2", "query", "kraftwerk").SearchResult2; len(s2.Album) != 1 || !s2.Album[0].IsDir || len(s2.Song) != 3 {
		t.Fatalf("search2: %+v", s2)
	}

	// favorites: star an album, a song and an artist, all show up starred (in pafs too)
	call("star", "albumId", al.ID, "id", al.Song[0].ID, "artistId", kraftwerk)
	st := call("getStarred2").Starred2
	if len(st.Album) != 1 || st.Album[0].ID != al.ID || len(st.Song) != 1 || st.Album[0].Starred == "" ||
		len(st.Artist) != 1 || st.Artist[0].ID != kraftwerk || st.Artist[0].Starred == "" {
		t.Fatalf("starred2: %+v", st)
	}
	if a := call("getArtist", "id", kraftwerk).Artist; a.Starred == "" || a.CoverArt != kraftwerk {
		t.Fatalf("starred artist: %+v", a)
	}
	var ids struct{ Artists []int64 }
	e.json("GET", "/api/favorites/ids", nil, 200, &ids)
	var favArtists struct{ Items []struct{ Name string } }
	e.json("GET", "/api/favorites/artists", nil, 200, &favArtists)
	if len(ids.Artists) != 1 || "a"+itoa(int(ids.Artists[0])) != kraftwerk || len(favArtists.Items) != 1 || favArtists.Items[0].Name != "Kraftwerk" {
		t.Fatalf("pafs artist favorites: %+v, %+v", ids, favArtists)
	}
	if a := call("getAlbum", "id", al.ID).Album; a.Starred == "" || a.Song[0].Starred == "" || a.Song[1].Starred != "" {
		t.Fatalf("starred marks: %+v", a)
	}
	if l := call("getAlbumList2", "type", "starred").AlbumList2.Album; len(l) != 1 {
		t.Fatalf("starred list: %+v", l)
	}
	var favs int
	e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM fav_folders) + (SELECT count(*) FROM fav_tracks) + (SELECT count(*) FROM fav_artists)`).Scan(&favs)
	if favs != 3 {
		t.Fatalf("%d pafs favorites, want 3", favs)
	}
	call("unstar", "albumId", al.ID, "id", al.Song[0].ID, "artistId", kraftwerk)
	if st := call("getStarred2").Starred2; len(st.Album)+len(st.Song)+len(st.Artist) != 0 || len(call("getStarred").Starred.Album) != 0 {
		t.Fatalf("after unstar: %+v", st)
	}

	// the favorite artists in pafs: last favorited first, by name, by newest release (keyset pages)
	var artistIDs []int64
	rows, _ := e.pool.Query(ctx, `SELECT id FROM artists WHERE release_count > 0 ORDER BY id`)
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		artistIDs = append(artistIDs, id)
	}
	rows.Close()
	for _, id := range artistIDs {
		e.json("PUT", "/api/favorites/artists/"+itoa(int(id)), nil, 200, nil)
	}
	if len(artistIDs) < 3 {
		t.Fatalf("%d artists", len(artistIDs))
	}
	for _, sort := range []string{"fav", "name", "date"} {
		var got []int64
		cur := ""
		for range artistIDs {
			var pg struct {
				Items []struct {
					ID     int64
					Latest string
				}
				Next *string
			}
			e.json("GET", "/api/favorites/artists?limit=1&sort="+sort+cur, nil, 200, &pg)
			for _, it := range pg.Items {
				got = append(got, it.ID)
			}
			if pg.Next == nil {
				break
			}
			cur = "&cursor=" + url.QueryEscape(*pg.Next)
		}
		if len(got) != len(artistIDs) {
			t.Fatalf("sort %s: %v of %v", sort, got, artistIDs)
		}
		if sort == "fav" && got[0] != artistIDs[len(artistIDs)-1] {
			t.Fatalf("fav order: %v", got)
		}
	}
	for _, id := range artistIDs {
		e.json("DELETE", "/api/favorites/artists/"+itoa(int(id)), nil, 200, nil)
	}

	// playlists: made in the app, changed, a smart one from pafs is drawn and stays read only
	pl := call("createPlaylist", "name", "from the app", "songId", al.Song[2].ID, "songId", al.Song[0].ID).Playlist
	if pl.Name != "from the app" || len(pl.Entry) != 2 || pl.Entry[0].ID != al.Song[2].ID {
		t.Fatalf("created: %+v", pl)
	}
	call("updatePlaylist", "playlistId", pl.ID, "name", "renamed", "songIndexToRemove", "0", "songIdToAdd", al.Song[1].ID)
	if p := call("getPlaylist", "id", pl.ID).Playlist; p.Name != "renamed" || len(p.Entry) != 2 || p.Entry[0].ID != al.Song[0].ID || p.Entry[1].ID != al.Song[1].ID {
		t.Fatalf("updated: %+v", p)
	}
	call("createPlaylist", "playlistId", pl.ID, "songId", al.Song[2].ID)
	if p := call("getPlaylist", "id", pl.ID).Playlist; len(p.Entry) != 1 {
		t.Fatalf("replaced: %+v", p)
	}
	e.json("POST", "/api/playlists", map[string]any{"name": "german", "rules": map[string]any{"langs": []string{"de"}, "mode": "releases", "max": 1}}, 201, nil)
	ps := call("getPlaylists").Playlists.Playlist
	if len(ps) != 2 || ps[0].Name != "german" || ps[0].Comment == "" {
		t.Fatalf("playlists: %+v", ps)
	}
	if p := call("getPlaylist", "id", ps[0].ID).Playlist; len(p.Entry) != 3 {
		t.Fatalf("smart playlist: %+v", p)
	}
	p := url.Values{"u": {"tester"}, "t": {hex.EncodeToString(sum[:])}, "s": {"s4lt"}, "f": {"json"}, "playlistId": {ps[0].ID}, "name": {"x"}}
	resp, _ := http.Get(e.srv.URL + "/rest/updatePlaylist?" + p.Encode())
	var out map[string]ssLib
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out["subsonic-response"].Status != "failed" {
		t.Fatal("a smart playlist was changed from the app")
	}
	call("deletePlaylist", "id", pl.ID)
	if len(call("getPlaylists").Playlists.Playlist) != 1 {
		t.Fatal("playlist not deleted")
	}

	// the artist picture is the cover of its newest release (the fixtures have none, and an unknown
	// artist has none: the placeholder image, like Navidrome)
	cover := func(id string) string {
		p := url.Values{"u": {"tester"}, "t": {hex.EncodeToString(sum[:])}, "s": {"s4lt"}, "id": {id}}
		resp, err := http.Get(e.srv.URL + "/rest/getCoverArt?" + p.Encode())
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !bytes.HasPrefix(b, []byte{0x89, 'P', 'N', 'G'}) {
			return "not a png"
		}
		return strconv.Itoa(resp.StatusCode) + " " + resp.Header.Get("Content-Type")
	}
	if c, c2 := cover(kraftwerk), cover("a999999"); c != "200 image/png" || c2 != "200 image/png" {
		t.Fatalf("artist cover: %s, %s", c, c2)
	}
	// a single artist carries artistImageUrl (like Navidrome); the artist list does not (its size)
	if img := call("getArtist", "id", kraftwerk).Artist.ImageURL; !strings.HasPrefix(img, e.srv.URL+"/rest/getCoverArt?") || !strings.Contains(img, "id="+kraftwerk) {
		t.Fatalf("artistImageUrl: %q", img)
	}
	countArtists := func() (n int) {
		for _, ix := range call("getArtists").Artists.Index {
			for _, a := range ix.Artist {
				if a.ImageURL != "" {
					t.Fatalf("artistImageUrl in the list: %s", a.Name)
				}
				n++
			}
		}
		return n
	}
	// SUBSONIC_ARTISTS_MIN_RELEASES: the artist lists (getArtists, search3 without words) hold only the
	// artists with that many releases; a search with words still finds the others
	var allA, twoA int
	e.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE release_count + book_count >= 1),
		count(*) FILTER (WHERE release_count + book_count >= 2) FROM artists`).Scan(&allA, &twoA)
	if n := countArtists(); n != allA {
		t.Fatalf("all artists: %d, want %d", n, allA)
	}
	e.cfg.SubsonicArtistMin = 2
	if n := countArtists(); n != twoA {
		t.Fatalf("artists with 2 releases: %d, want %d", n, twoA)
	}
	if n := len(call("search3", "query", "", "artistCount", "5000", "albumCount", "0", "songCount", "0").SearchResult3.Artist); n != twoA {
		t.Fatalf("search3 without words: %d artists, want %d", n, twoA)
	}
	if twoA == allA || len(call("search3", "query", "Kraftwerk", "albumCount", "0", "songCount", "0").SearchResult3.Artist) != 1 {
		t.Fatalf("search with words (artists %d / %d)", twoA, allA)
	}
	e.cfg.SubsonicArtistMin = 1

	// the play queue: saved by one app, picked up by another; without ids it is removed
	if q := call("getPlayQueue").PlayQueue; q != nil {
		t.Fatalf("play queue before any save: %+v", q)
	}
	// NaviBeat sends empty ids along: they are skipped
	call("savePlayQueue", "id", al.Song[2].ID, "id", al.Song[0].ID, "id", "", "current", al.Song[0].ID, "position", "12345", "c", "phone")
	q := call("getPlayQueue", "c", "desktop").PlayQueue
	if q == nil || len(q.Entry) != 2 || q.Entry[0].ID != al.Song[2].ID || q.Current != al.Song[0].ID || q.Position != 12345 ||
		q.ChangedBy != "phone" || q.Username != "tester" {
		t.Fatalf("play queue: %+v", q)
	}
	call("savePlayQueue")
	if q := call("getPlayQueue").PlayQueue; q != nil {
		t.Fatalf("play queue not removed: %+v", q)
	}

	// now playing from an app: in the online list of pafs (no stream open) and in getNowPlaying
	call("scrobble", "id", al.Song[1].ID, "submission", "false", "c", "Symfonium")
	var online []struct {
		Username   string
		NowPlaying *struct {
			Title, Device string
			Playing       bool
		}
	}
	e.json("GET", "/api/chat/online", nil, 200, &online)
	if len(online) != 1 || online[0].Username != "tester" || online[0].NowPlaying == nil || online[0].NowPlaying.Device != "Symfonium" ||
		!online[0].NowPlaying.Playing || online[0].NowPlaying.Title != al.Song[1].Title {
		t.Fatalf("online: %+v", online)
	}
	if np := call("getNowPlaying").NowPlaying.Entry; len(np) != 1 || np[0].ID != al.Song[1].ID || np[0].Username != "tester" || np[0].PlayerName != "Symfonium" {
		t.Fatalf("now playing: %+v", np)
	}

	// artist info: every field there (NaviBeat fails on an empty answer), the images are the artist's cover
	if ai := call("getArtistInfo2", "id", kraftwerk).ArtistInfo2; ai == nil || ai.Biography == nil || ai.SimilarArtist == nil ||
		!strings.HasPrefix(ai.MediumImage, e.srv.URL+"/rest/getCoverArt?") || !strings.Contains(ai.MediumImage, "id="+kraftwerk) ||
		!strings.Contains(ai.MediumImage, "size=300") || !strings.Contains(ai.MediumImage, "u=tester") {
		t.Fatalf("artist info: %+v", ai)
	}
	if ts := call("getTopSongs", "artist", "Kraftwerk").TopSongs; ts == nil || ts.Song == nil {
		t.Fatalf("top songs: %+v", ts)
	}

	// features pafs does not have answer empty
	for _, m := range []string{"getArtistInfo2", "getAlbumInfo2", "getTopSongs", "getSimilarSongs2", "getLyrics", "getInternetRadioStations"} {
		call(m, "id", al.ID)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
