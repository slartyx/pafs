package release

import "testing"

func TestLang(t *testing.T) {
	for name, want := range map[string]string{
		"Die_Toten_Hosen-Opium_Fuers_Volk-DE-1996-GRP":             "de",
		"Artist-Title-(CAT001)-FI-WEB-2024-GRP":                    "fi",
		"Kent-Isola-SE-CD-1997-GRP":                                "sv",
		"Artist-Title-DE-FR-2004-GRP":                              "de", // the first tag
		"Artist-Title-RETAIL-JP-CD-2001-GRP":                       "ja",
		"Some_Artist-Some_Title-(LA001)-WEB-2024-GRP":              "", // no tag: English or no vocals
		"Artist-Title-FM-12-31-2004-GRP":                           "", // radio rip
		"Artist-Title-(Promo)-VINYL-BOOTLEG-LIVE-SAT-DAB-2004-GRP": "",
		"Artist-Title-CABLE-DVBC-DVBS-REMASTER-WEB-2004-GRP":       "",
		"Artist-Title-UK-CDS-2004-GRP":                             "", // a country, not a language
		"VA-Title-CD-EP-LP-2004-GRP":                               "",
		"Artist-IT-WEB-2004-GRP":                                   "", // the title
		"Artist-Title-WEB-2004-NO":                                 "", // the group
		"Artist-Title-de-2004-GRP":                                 "", // only upper case tags
		"Artist-Title-(DE-01)-2004-GRP":                            "", // inside parentheses
		"Artist - Title DE (2004)":                                 "", // plain name
		"Artist-Title":                                             "",
	} {
		if got := Lang(name); got != want {
			t.Errorf("Lang(%q) = %q, want %q", name, got, want)
		}
	}
}

// A language tag ends the title like the other tags do.
func TestParseLangTagEndsTitle(t *testing.T) {
	if got := Parse("Kent-Isola-SE-1997-GRP").Title; got != "Isola" {
		t.Errorf("title %q, want Isola", got)
	}
}
