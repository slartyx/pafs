package api_test

import (
	"slices"
	"testing"
)

// The sidebar quick filter: labels/artists by name, the folder tree with the ancestors of each match.
func TestSidebarFilter(t *testing.T) {
	e := setup(t)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	var lbls page[struct {
		Name string `json:"name"`
	}]
	e.json("GET", "/api/labels?q=fab", nil, 200, &lbls)
	if len(lbls.Items) != 1 || lbls.Items[0].Name != "Fabric" || lbls.Total == nil || *lbls.Total != 1 {
		t.Fatalf("labels?q=fab: %+v total %v, want only Fabric", lbls.Items, lbls.Total)
	}
	e.json("GET", "/api/labels?q=nothing+like+this", nil, 200, &lbls)
	if len(lbls.Items) != 0 {
		t.Fatalf("labels without a match: %+v", lbls.Items)
	}

	type tree struct {
		Items []struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			ParentID *int64 `json:"parentId"`
		} `json:"items"`
		Matches []int64 `json:"matches"`
		More    bool    `json:"more"`
	}
	var tr tree
	// "24-1" is part of "2024-10" only (a substring, not a word prefix)
	e.json("GET", "/api/folders/tree?q=24-1", nil, 200, &tr)
	var names []string
	for _, f := range tr.Items {
		names = append(names, f.Name)
	}
	slices.Sort(names)
	if len(tr.Matches) != 1 || !slices.Equal(names, []string{"2024", "2024-10", "Months"}) {
		t.Fatalf("tree?q=24-1: matches %v, items %v; want 2024-10 with its ancestors 2024 and the library root", tr.Matches, names)
	}
	// releases are not part of the tree
	e.json("GET", "/api/folders/tree?q=some_artist", nil, 200, &tr)
	if len(tr.Matches) != 0 || len(tr.Items) != 0 {
		t.Fatalf("tree?q=some_artist: %+v, want nothing (releases are not in the tree)", tr)
	}
	e.json("GET", "/api/folders/tree", nil, 200, &tr)
	if len(tr.Items) != 0 {
		t.Fatalf("tree without q: %+v", tr)
	}
}
