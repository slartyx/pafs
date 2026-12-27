package release

import (
	"strings"
	"testing"
)

const aliasFile = "\xef\xbb\xbf; label aliases - label name = folder name or code\r\n" +
	";   Soma Quality Recordings=SOMA\r\n" +
	"\r\n" +
	"fabric Originals=FABRIC\r\n" +
	"  fabric SELECTS = FABRIC  \r\n" +
	"Acker Dub=ACKER\r\n" +
	"Some Sublabel=Some_Sub_Label_(SSL)\r\n" +
	"Shared Code=ABC\r\n" +
	"Nowhere Records=Nowhere_(NWH)\r\n" +
	"no equals sign\r\n" +
	"=FABRIC\r\n" +
	"Empty Target=\r\n"

func TestParseAliases(t *testing.T) {
	a, err := ParseAliases(strings.NewReader(aliasFile))
	if err != nil {
		t.Fatal(err)
	}
	want := Aliases{
		"fabricoriginals": "FABRIC",
		"fabricselects":   "FABRIC",
		"ackerdub":        "ACKER",
		"somesub":         "Some_Sub_Label_(SSL)",
		"sharedcode":      "ABC",
		"nowhere":         "Nowhere_(NWH)",
	}
	if len(a) != len(want) {
		t.Fatalf("got %v, want %v", a, want)
	}
	for k, v := range want {
		if a[k] != v {
			t.Errorf("%q: got %q, want %q", k, a[k], v)
		}
	}
}

func TestParseAliasesWindows1252(t *testing.T) {
	a, err := ParseAliases(strings.NewReader("K\xf6ln Rec=KOELN\n"))
	if err != nil {
		t.Fatal(err)
	}
	if a["koln"] != "KOELN" {
		t.Fatalf("got %v", a)
	}
}

func TestResolve(t *testing.T) {
	a, _ := ParseAliases(strings.NewReader(aliasFile))
	folders := NewLabelFolders([]string{"Fabric_(FABRIC)", "Acker_Dub_Records_(ACKER)", "Some_Sub_Label_(SSL)", "One_(ABC_X1)", "Two_(ABC)", "Kompakt"})
	cases := []struct {
		label, name, code string
		ok                bool
	}{
		{"fabric Originals", "Fabric", "FABRIC", true},    // folder name without the code
		{"FABRIC-selects", "Fabric", "FABRIC", true},      // case and punctuation ignored
		{"Acker Dub", "Acker Dub Records", "ACKER", true}, // code
		{"Some Sublabel", "Some Sub Label", "SSL", true},  // full folder name
		{"Shared Code", "ABC", "", true},                  // code ABC in two folders: no folder, the target itself
		{"Nowhere Records", "Nowhere", "NWH", true},       // no folder: the target read as a folder name
		{"Kompakt", "", "", false},                        // no alias
	}
	for _, c := range cases {
		name, code, ok := a.Resolve(c.label, folders)
		if name != c.name || code != c.code || ok != c.ok {
			t.Errorf("Resolve(%q) = %q %q %v, want %q %q %v", c.label, name, code, ok, c.name, c.code, c.ok)
		}
	}
	if name, _, _ := a.Resolve("fabric Originals", nil); name != "FABRIC" {
		t.Errorf("without folders: %q", name)
	}
	var none Aliases
	if _, _, ok := none.Resolve("fabric Originals", folders); ok {
		t.Error("nil aliases resolved")
	}
}

func TestLabelFoldersFind(t *testing.T) {
	f := NewLabelFolders([]string{"Ninja_Tune_(ZEN)", "Ninja_Tune_Records_(NT)", "Two_(AB_CDE)"})
	for target, want := range map[string]string{
		"ninja tune":       "Ninja_Tune_(ZEN)", // first folder with that name key wins
		"Ninja_Tune_(ZEN)": "Ninja_Tune_(ZEN)",
		"zen":              "Ninja_Tune_(ZEN)",
		"CDE":              "Two_(AB_CDE)",
		"AB":               "", // codes shorter than 3 are not indexed
		"Two":              "Two_(AB_CDE)",
	} {
		if got, _ := f.Find(target); got != want {
			t.Errorf("Find(%q) = %q, want %q", target, got, want)
		}
	}
}
