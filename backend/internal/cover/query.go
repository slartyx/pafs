package cover

import (
	"regexp"
	"strings"
)

// The title a search asks for: dir names and tags carry things no catalogue has in the title –
// the label in brackets ("Hydro-(Shitkatapult)"), the catalog number, the format ("Hydro Vinyl",
// "(Retail)"). They make exact searches (Discogs release_title, MusicBrainz release:"…") miss.

// formatWords: formats and editions that stand after a title, never part of it
var formatWords = map[string]bool{
	"vinyl": true, "cd": true, "cdm": true, "cds": true, "cdr": true, "cdep": true, "web": true, "retail": true, "promo": true,
	"lp": true, "12inch": true, "10inch": true, "7inch": true, "12": true, "2cd": true, "3cd": true, "4cd": true, "2lp": true, "3lp": true,
	"mcd": true, "dvd": true, "flac": true, "mp3": true,
}

var brackets = regexp.MustCompile(`[\(\[]([^\)\]]*)[\)\]]`)

// CleanTitle drops from a title what is not part of it: bracketed parts that name the label or
// the catalog number or are a format, and format words at the end. drop: the label name, its
// code, the catalog number. The title stays as it was when nothing would be left.
func CleanTitle(title string, drop ...string) string {
	t := strings.NewReplacer("_", " ").Replace(title)
	gone := map[string]bool{}
	for _, d := range drop {
		if f := fold(d); f != "" {
			gone[f] = true
		}
	}
	t = brackets.ReplaceAllStringFunc(t, func(m string) string {
		inner := fold(m)
		if gone[inner] || formatWords[inner] {
			return " "
		}
		return m
	})
	words := strings.Fields(strings.ReplaceAll(t, "-", " - "))
	for len(words) > 0 {
		last := words[len(words)-1]
		if f := fold(last); last == "-" || formatWords[f] || gone[f] {
			words = words[:len(words)-1]
			continue
		}
		break
	}
	out := strings.Join(words, " ")
	out = strings.ReplaceAll(out, " - ", "-")
	out = strings.Trim(out, " -")
	if fold(out) == "" {
		return strings.TrimSpace(strings.ReplaceAll(title, "_", " "))
	}
	return out
}
