package normalize

import (
	"sort"
	"testing"
)

func TestFold(t *testing.T) {
	cases := map[string]string{
		"Björk_-_Homogénic":       "bjork - homogenic",
		"  Straße   der  Lieder ": "strasse der lieder",
		"Sigur Rós":               "sigur ros",
		"ÆON":                     "aeon",
	}
	for in, want := range cases {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNaturalOrder(t *testing.T) {
	in := []string{"Track 10", "track 2", "Track 1", "CD2", "CD10", "cd1"}
	keys := map[string]string{}
	for _, s := range in {
		keys[s] = Natural(s)
	}
	sort.Slice(in, func(i, j int) bool { return keys[in[i]] < keys[in[j]] })
	want := []string{"cd1", "CD2", "CD10", "Track 1", "track 2", "Track 10"}
	for i := range want {
		if in[i] != want[i] {
			t.Fatalf("natural order = %v, want %v", in, want)
		}
	}
}

func TestSortName(t *testing.T) {
	arts := []string{"the", "die"}
	if got := SortName("The Prodigy", arts); got != "prodigy" {
		t.Errorf("got %q", got)
	}
	if got := SortName("The", arts); got != "the" {
		t.Errorf("article-only name must stay: %q", got)
	}
}

func TestSameKey(t *testing.T) {
	same := []string{"Ninja_Tune", "Ninja Tune Records", "ninja tune", "The Ninja Tune Music"}
	k := SameKey(same[0])
	for _, s := range same[1:] {
		if SameKey(s) != k {
			t.Errorf("SameKey(%q) = %q, want %q", s, SameKey(s), k)
		}
	}
	if SameKey("Кино") == "" {
		t.Error("non-latin names must not produce an empty key")
	}
}

func TestEscapeLike(t *testing.T) {
	if got := EscapeLike(`50%_a\b`); got != `50\%\_a\\b` {
		t.Errorf("got %q", got)
	}
}
