package release

import "strings"

// langTags: the language tags of scene names (-DE-, -FI-, …) and their ISO 639-1 code. The scene
// uses some country codes (SE, DK, JP, CZ, GR), so these are mapped. English has no tag (it is the
// default), and neither have releases without vocals. Left out on purpose: format and source tags
// (CD, EP, LP, VA, FM, …) and country codes that name no language (UK, US, CA, AU, AT, CH, BE).
var langTags = map[string]string{
	"DE": "de", "FR": "fr", "ES": "es", "IT": "it", "NL": "nl", "PT": "pt", "BR": "pt",
	"SE": "sv", "SV": "sv", "NO": "no", "DK": "da", "DA": "da", "FI": "fi", "IS": "is",
	"PL": "pl", "CZ": "cs", "CS": "cs", "SK": "sk", "HU": "hu", "SI": "sl", "SL": "sl",
	"HR": "hr", "RS": "sr", "SR": "sr", "BG": "bg", "RO": "ro", "GR": "el", "EL": "el",
	"TR": "tr", "RU": "ru", "UA": "uk", "EE": "et", "ET": "et", "LV": "lv", "LT": "lt",
	"JP": "ja", "JA": "ja", "KR": "ko", "KO": "ko", "CN": "zh", "ZH": "zh",
}

// Lang is the language a scene release name is tagged with (Artist-Title-DE-2004-GRP -> "de"), or
// "" without a tag (English, no vocals) and for plain names ("Artist - Title (2004)"). The tag must
// be a whole upper case token after artist and title and before the group, so a title "IT" or a
// group "NO" is no language; the first tag counts.
func Lang(name string) string {
	if strings.Contains(name, " - ") {
		return ""
	}
	tok := tokens(name)
	for i := 2; i < len(tok)-1; i++ {
		if l := langTags[tok[i]]; l != "" {
			return l
		}
	}
	return ""
}
