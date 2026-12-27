package api_test

import (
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

type ssChild struct {
	ID          string `json:"id"`
	Parent      string `json:"parent"`
	IsDir       bool   `json:"isDir"`
	Title       string `json:"title"`
	CoverArt    string `json:"coverArt"`
	AlbumID     string `json:"albumId"`
	ArtistID    string `json:"artistId"`
	Suffix      string `json:"suffix"`
	ContentType string `json:"contentType"`
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	Starred     string `json:"starred"`
}

type ssResp struct {
	Status       string `json:"status"`
	OpenSubsonic bool   `json:"openSubsonic"`
	Error        *struct {
		Code int `json:"code"`
	} `json:"error"`
	OpenSubsonicExtensions []struct {
		Name string `json:"name"`
	} `json:"openSubsonicExtensions"`
	MusicFolders struct {
		MusicFolder []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"musicFolder"`
	} `json:"musicFolders"`
	Indexes struct {
		Index []struct {
			Name   string `json:"name"`
			Artist []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"artist"`
		} `json:"index"`
	} `json:"indexes"`
	Directory struct {
		ID    string    `json:"id"`
		Name  string    `json:"name"`
		Child []ssChild `json:"child"`
	} `json:"directory"`
	RandomSongs struct {
		Song []ssChild `json:"song"`
	} `json:"randomSongs"`
	User struct {
		Username   string `json:"username"`
		StreamRole bool   `json:"streamRole"`
		Folder     []int  `json:"folder"`
	} `json:"user"`
}

// The Subsonic API: app password logins, JSON and XML, browsing by dirs, streaming, scrobbling.
func TestSubsonic(t *testing.T) {
	e := genSetup(t)
	ctx := context.Background()
	raw := func(method string, params url.Values) *http.Response {
		t.Helper()
		resp, err := http.Get(e.srv.URL + "/rest/" + method + ".view?" + params.Encode())
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	call := func(method string, params url.Values) ssResp {
		t.Helper()
		params.Set("f", "json")
		params.Set("v", "1.16.1")
		params.Set("c", "test")
		resp := raw(method, params)
		defer resp.Body.Close()
		var out map[string]ssResp
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return out["subsonic-response"]
	}
	failsWith := func(code int, method string, params url.Values) {
		t.Helper()
		if r := call(method, params); r.Status != "failed" || r.Error == nil || r.Error.Code != code {
			t.Fatalf("%s %v: %+v, want error %d", method, params, r, code)
		}
	}

	// no app password yet: nothing gets in; the extensions are open to everybody
	failsWith(40, "ping", url.Values{"u": {"tester"}, "p": {"tester-password"}}) // never the login password
	if r := call("getOpenSubsonicExtensions", url.Values{}); r.Status != "ok" || !r.OpenSubsonic || len(r.OpenSubsonicExtensions) != 2 {
		t.Fatalf("extensions: %+v", r)
	}
	// the app password is chosen: 8+ characters, never the login password
	e.json("PUT", "/api/me/subsonic", map[string]string{"password": "short"}, 400, nil)
	e.json("PUT", "/api/me/subsonic", map[string]string{"password": "tester-password"}, 400, nil)
	e.json("GET", "/api/me/subsonic/password", nil, 404, nil) // none yet
	key := struct{ Password string }{"my phone pw 1"}
	e.json("PUT", "/api/me/subsonic", map[string]string{"password": key.Password}, 200, nil)
	// the own app password can be shown in the settings
	var shown struct{ Password string }
	e.json("GET", "/api/me/subsonic/password", nil, 200, &shown)
	if shown.Password != key.Password {
		t.Fatalf("shown app password: %q", shown.Password)
	}
	sum := md5.Sum([]byte(key.Password + "s4lt"))
	token := hex.EncodeToString(sum[:])
	creds := func() url.Values { return url.Values{"u": {"Tester"}, "t": {token}, "s": {"s4lt"}} }
	for _, c := range []url.Values{creds(), {"u": {"tester"}, "p": {key.Password}},
		{"u": {"tester"}, "p": {"enc:" + hex.EncodeToString([]byte(key.Password))}}} {
		if r := call("ping", c); r.Status != "ok" {
			t.Fatalf("ping %v: %+v", c, r)
		}
	}
	failsWith(40, "ping", url.Values{"u": {"tester"}, "t": {token}, "s": {"other"}})
	failsWith(42, "ping", url.Values{"apiKey": {key.Password}}) // no api keys: a chosen password names no user
	failsWith(10, "ping", url.Values{"u": {"tester"}})
	failsWith(0, "createShare", creds())
	var info struct{ Enabled bool }
	e.json("GET", "/api/me/subsonic", nil, 200, &info)
	if !info.Enabled {
		t.Fatal("app password not shown as set")
	}

	// XML by default; formPost: the parameters in the body
	resp := raw("ping", creds())
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), `<subsonic-response xmlns="http://subsonic.org/restapi" status="ok" version="1.16.1" type="pafs"`) {
		t.Fatalf("xml: %s", body)
	}
	form := creds()
	form.Set("f", "json")
	resp, err := http.PostForm(e.srv.URL+"/rest/ping", form)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), `"status":"ok"`) {
		t.Fatalf("form post: %s", body)
	}

	if r := call("getUser", url.Values{"username": {"tester"}, "u": {"tester"}, "t": {token}, "s": {"s4lt"}}); r.User.Username != "tester" || !r.User.StreamRole || len(r.User.Folder) != 2 {
		t.Fatalf("user: %+v", r.User)
	}
	if r := call("getMusicFolders", creds()); len(r.MusicFolders.MusicFolder) != 2 {
		t.Fatalf("music folders: %+v", r.MusicFolders)
	}
	// indexes: the label dirs of the label library, by letter
	p := creds()
	var labels int
	e.pool.QueryRow(ctx, `SELECT id FROM libraries WHERE name = 'Labels'`).Scan(&labels)
	p.Set("musicFolderId", strconv.Itoa(labels))
	ix := call("getIndexes", p).Indexes.Index
	var labelA string
	for _, i := range ix {
		for _, a := range i.Artist {
			if a.Name == "Label_A_(LA)" {
				labelA = a.ID
				if i.Name != "L" {
					t.Fatalf("Label_A under %q", i.Name)
				}
			}
		}
	}
	if labelA == "" {
		t.Fatalf("indexes: %+v", ix)
	}

	// directories: label dir -> releases (with covers) -> disc dirs -> songs
	dir := func(id string) []ssChild {
		t.Helper()
		p := creds()
		p.Set("id", id)
		r := call("getMusicDirectory", p)
		if r.Status != "ok" {
			t.Fatalf("directory %s: %+v", id, r)
		}
		return r.Directory.Child
	}
	find := func(cs []ssChild, title string) ssChild {
		t.Helper()
		for _, c := range cs {
			if c.Title == title {
				return c
			}
		}
		t.Fatalf("%q not in %+v", title, cs)
		return ssChild{}
	}
	rel := find(dir(labelA), "Kraftwerk-Mensch_Maschine-(LA010)-DE-1978-GRP")
	if !rel.IsDir || rel.CoverArt != rel.ID {
		t.Fatalf("release: %+v", rel)
	}
	cd1 := find(dir(rel.ID), "CD1")
	songs := dir(cd1.ID)
	if len(songs) != 2 {
		t.Fatalf("CD1: %+v", songs)
	}
	song := songs[0]
	if song.IsDir || song.Parent != cd1.ID || song.AlbumID != rel.ID || song.CoverArt != rel.ID || song.Suffix != "mp3" ||
		song.ContentType != "audio/mpeg" || !strings.HasSuffix(song.Path, "/CD1/101-kraftwerk-die_roboter.mp3") {
		t.Fatalf("song: %+v", song)
	}
	p = creds()
	p.Set("id", "d999999")
	failsWith(70, "getMusicDirectory", p)

	// stream / download: the original file
	for _, m := range []string{"stream", "download"} {
		p := creds()
		p.Set("id", song.ID)
		resp := raw(m, p)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || int64(len(b)) != song.Size || resp.Header.Get("Content-Type") != "audio/mpeg" {
			t.Fatalf("%s: %d, %d bytes of %d, %s", m, resp.StatusCode, len(b), song.Size, resp.Header.Get("Content-Type"))
		}
	}
	// a cover: these releases have none, so the placeholder image comes (like Navidrome, not 404)
	p = creds()
	p.Set("id", rel.ID)
	if resp := raw("getCoverArt", p); resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("cover: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	// scrobble counts a play; now playing does not
	countPlays := func() (n int) {
		e.pool.QueryRow(ctx, `SELECT count(*) FROM plays`).Scan(&n)
		return n
	}
	before := countPlays()
	p = creds()
	p.Set("id", song.ID)
	p.Set("submission", "false")
	call("scrobble", p)
	p.Del("submission")
	if r := call("scrobble", p); r.Status != "ok" || countPlays() != before+1 {
		t.Fatalf("scrobble: %+v, plays %d -> %d", r, before, countPlays())
	}

	p = creds()
	p.Set("size", "2")
	if r := call("getRandomSongs", p); len(r.RandomSongs.Song) != 2 || r.RandomSongs.Song[0].ID[0] != 't' {
		t.Fatalf("random songs: %+v", r.RandomSongs)
	}
	failsWith(10, "getAlbumList2", creds()) // type is required

	// a new password replaces the old one; revoked, the app stops getting in
	e.json("PUT", "/api/me/subsonic", map[string]string{"password": "another pw 2"}, 200, nil)
	failsWith(40, "ping", creds())
	if r := call("ping", url.Values{"u": {"tester"}, "p": {"another pw 2"}}); r.Status != "ok" {
		t.Fatalf("new password: %+v", r)
	}
	e.json("DELETE", "/api/me/subsonic", nil, 200, nil)
	failsWith(40, "ping", url.Values{"u": {"tester"}, "p": {"another pw 2"}})
}
