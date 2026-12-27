package api_test

import (
	"strconv"
	"testing"
)

func TestListImport(t *testing.T) {
	e := genSetup(t)
	var res struct {
		Name  string `json:"name"`
		Found []struct {
			Entry   string `json:"entry"`
			Release *struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"release"`
			Track *struct {
				ID    int64  `json:"id"`
				Title string `json:"title"`
			} `json:"track"`
		} `json:"found"`
		Missing  []struct{ Artist, Title string } `json:"missing"`
		TrackIDs []int64                          `json:"trackIds"`
	}
	text := "Home  News  Features\nBest Albums 2024\n1. Eppu Normaali – Kaljaa (Some Label)\n" +
		"Kraftwerk\nMensch Maschine\nLA010\n3. Kraftwerk - Spacelab\n4. Nobody - Nothing\nfooter"
	e.json("POST", "/api/playlists/import", map[string]string{"text": text}, 200, &res)
	if res.Name != "Best Albums 2024" {
		t.Errorf("name %q", res.Name)
	}
	if len(res.Found) != 3 || res.Found[0].Release == nil || res.Found[1].Release == nil || res.Found[2].Track == nil {
		t.Fatalf("found %+v", res.Found)
	}
	if len(res.Missing) != 1 || res.Missing[0].Artist != "Nobody" || res.Missing[0].Title != "Nothing" {
		t.Errorf("missing %v", res.Missing)
	}
	// 2 + 3 tracks of the releases, then the track
	if len(res.TrackIDs) != 6 || res.TrackIDs[5] != res.Found[2].Track.ID {
		t.Errorf("track ids %v", res.TrackIDs)
	}
	e.json("POST", "/api/playlists/import", map[string]string{"text": " "}, 400, nil)

	// the wanted list: a missing entry stays open, one in the collection is found at once
	var added struct{ Added int }
	e.json("POST", "/api/wanted", map[string]any{"source": res.Name, "items": []map[string]string{
		{"artist": "Nobody", "title": "Nothing"}, {"artist": "Kraftwerk", "title": "Mensch-Maschine (LA010)"}, {"artist": "nobody", "title": "nothing"},
	}}, 200, &added)
	if added.Added != 2 {
		t.Fatalf("added %d", added.Added)
	}
	var count struct{ Open, Found, New int }
	e.json("GET", "/api/wanted/count", nil, 200, &count)
	if count.Open != 1 || count.Found != 1 || count.New != 1 {
		t.Fatalf("count %+v", count)
	}
	var list struct {
		Items []struct {
			ID      int64
			Artist  string
			New     bool
			Source  *string
			Release *struct{ ID int64 }
		}
	}
	e.json("GET", "/api/wanted", nil, 200, &list)
	if len(list.Items) != 2 || list.Items[0].Release == nil || !list.Items[0].New || list.Items[1].Release != nil ||
		list.Items[1].Source == nil || *list.Items[1].Source != "Best Albums 2024" {
		t.Fatalf("list %+v", list)
	}
	e.json("GET", "/api/wanted/count", nil, 200, &count)
	if count.New != 0 {
		t.Errorf("seen: %+v", count)
	}
	e.json("DELETE", "/api/wanted/found", nil, 200, nil)
	e.json("DELETE", "/api/wanted/"+strconv.FormatInt(list.Items[1].ID, 10), nil, 200, nil)
	e.json("GET", "/api/wanted/count", nil, 200, &count)
	if count.Open != 0 || count.Found != 0 {
		t.Errorf("after delete %+v", count)
	}

	// entries of a playlist: an open one added before the playlist joins it, its list filters
	e.json("POST", "/api/wanted", map[string]any{"items": []map[string]string{{"artist": "Nobody", "title": "Nothing"}}}, 200, &added)
	var pl struct{ ID int64 }
	e.json("POST", "/api/playlists", map[string]any{"name": res.Name, "trackIds": res.TrackIDs}, 201, &pl)
	e.json("POST", "/api/wanted", map[string]any{"playlistId": pl.ID, "items": []map[string]string{
		{"artist": "Nobody", "title": "Nothing"}, {"artist": "Somebody", "title": "Something"},
	}}, 200, &added)
	if added.Added != 1 {
		t.Errorf("added to playlist %d", added.Added)
	}
	e.json("POST", "/api/wanted", map[string]any{"items": []map[string]string{{"artist": "Other", "title": "Thing"}}}, 200, &added)
	e.json("POST", "/api/wanted", map[string]any{"playlistId": pl.ID + 1000, "items": []map[string]string{{"artist": "A", "title": "B"}}}, 404, nil)
	var of struct{ Items []struct{ PlaylistID *int64 } }
	e.json("GET", "/api/wanted?playlist="+strconv.FormatInt(pl.ID, 10), nil, 200, &of)
	if len(of.Items) != 2 || of.Items[0].PlaylistID == nil || *of.Items[0].PlaylistID != pl.ID {
		t.Errorf("playlist's entries %+v", of.Items)
	}
	e.json("DELETE", "/api/playlists/"+strconv.FormatInt(pl.ID, 10), nil, 200, nil)
	e.json("GET", "/api/wanted", nil, 200, &of)
	if len(of.Items) != 3 || of.Items[0].PlaylistID != nil {
		t.Errorf("after playlist delete %+v", of.Items)
	}
}
