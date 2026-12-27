package api_test

import (
	"context"
	"fmt"
	"testing"
)

// Tracks carry the release's label and, without a genre tag, the release's genre: the player shows
// them for releases whose files have no tags (the test files have none).
func TestTrackGenreAndLabel(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	type tr struct {
		Genre *string `json:"genre"`
		Label *string `json:"label"`
	}
	tracksOf := func(name string) []tr {
		t.Helper()
		var id int64
		if err := e.pool.QueryRow(context.Background(), `SELECT id FROM folders WHERE name = $1`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		var p page[tr]
		e.json("GET", fmt.Sprintf("/api/folders/%d/tracks", id), nil, 200, &p)
		if len(p.Items) == 0 {
			t.Fatalf("%s: no tracks", name)
		}
		return p.Items
	}
	str := func(s *string) string {
		if s == nil {
			return "<nil>"
		}
		return *s
	}
	if got := tracksOf("Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")[0]; str(got.Label) != "Label A" {
		t.Errorf("label from the label folder: %q", str(got.Label))
	}
	if got := tracksOf("Merged_Artist-Second_Root-(LA009)-WEB-2023-GRP")[0]; str(got.Genre) != "Techno" || str(got.Label) != "Label A" {
		t.Errorf("genre from the [ZS] dir, label from the label folder: %q / %q", str(got.Genre), str(got.Label))
	}
	if got := tracksOf("Other_DJ-Originals_Mix-(FO001)-WEB-2024-GRP")[0]; str(got.Label) != "Fabric" {
		t.Errorf("label from the NFO via alias: %q", str(got.Label))
	}
}
