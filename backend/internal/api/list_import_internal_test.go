package api

import "testing"

func TestParseList(t *testing.T) {
	text := "Menu\nLogin\nThe Best Albums of 2024\n01. Kraftwerk – Mensch Maschine (Label A)\n" +
		"2) Burial \"Untrue\"\nEppu Normaali\nKaljaa\n• Someone - Something\n2024"
	got := parseList(text)
	want := []listEntry{
		{1, "Menu", "Login", false},
		{2, "Login", "The Best Albums of 2024", false},
		{4, "Kraftwerk", "Mensch Maschine (Label A)", true},
		{5, "Burial", "Untrue", true},
		{6, "Eppu Normaali", "Kaljaa", false},
		{8, "Someone", "Something", true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	if n := listName(text); n != "The Best Albums of 2024" {
		t.Errorf("name %q", n)
	}
	if n := listName("nothing here"); n != "imported list" {
		t.Errorf("name %q", n)
	}
}

func TestTitleKeys(t *testing.T) {
	for _, c := range [][2]string{
		{"Hydro (Shitkatapult)", "Hydro"},
		{"Hydro EP", "hydro"},
		{"Mensch_Maschine", "Mensch-Maschine"},
		{"Track (Original Mix)", "Track"},
	} {
		if !sameTitleKeys(titleKeys(c[0]), titleKeys(c[1])) {
			t.Errorf("%q and %q should meet: %v %v", c[0], c[1], titleKeys(c[0]), titleKeys(c[1]))
		}
	}
	if sameTitleKeys(titleKeys("Hydro"), titleKeys("Hydrogen")) {
		t.Error("hydro / hydrogen")
	}
	if k := artistKeys("Moderat & Apparat"); len(k) != 2 || k[1] != "moderat" {
		t.Errorf("artist keys %v", k)
	}
}
