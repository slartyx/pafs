// Package release reads scene-style release directory names and finds a release's label.
package release

import (
	"bufio"
	"bytes"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// Info is what a directory name says about a release.
type Info struct {
	Artist string
	Title  string
	Cat    string
	Source string
	Group  string
	Year   int
}

var (
	yearRe     = regexp.MustCompile(`^(19|20)\d\d$`)
	catParenRe = regexp.MustCompile(`^\((.+)\)$`)
	parenRe    = regexp.MustCompile(`\([^()]*\)`)
	catTokRe   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*\d\d+[A-Za-z]*$`) // ZEN195, C1LW026
	// catalog number in parentheses at the end of the title token: Stand_Up_(MMM8), EP_2_(MB011.2)
	catInTitleRe  = regexp.MustCompile(`\(([A-Z][A-Z0-9]*[ _.\-]?\d[A-Za-z0-9._\-]*)\)$`)
	notCatTitleRe = regexp.MustCompile(`(?i)^(EP|LP|CD|PART|VOL|DISC)[ _.\-]?\d+$`)
	notCatRe      = regexp.MustCompile(`(?i)^(\d+(bit|khz|kbps|cd|lp)|(cd|lp)\d+)$`)
	tagTokRe      = regexp.MustCompile(`(?i)^(SINGLE|EP|LP|MCD|CDS|CDM|CDR|PROPER|REPACK|DIRFIX|READNFO|LIMITED|REISSUE|REMASTERED|BOOTLEG|PROMO|DE|FR|NL|UK|US|\d+BIT|\d+KHZ)$`)
	sourceRe      = regexp.MustCompile(`(?i)^(WEB|CD|CDM|CDS|CDR|CDA|MCD|MCDS|VINYL|VLS|LP|SAT|DVB|DVBS|DVBC|CABLE|FM|DAB|LIVE|SBD|AUD|TAPE|MD|DVD|BD|BLURAY|MP3CD|HDTV|STREAM|WEBFLAC|FLAC|DIGITAL)$`)
	plainYearRe   = regexp.MustCompile(`\s*[\(\[]((?:19|20)\d\d)[\)\]]\s*$`)
	labelDirRe    = regexp.MustCompile(`^(.*)_\(([^)]+)\)$`)
	tagDirRe      = regexp.MustCompile(`(?i)^\[[^\]]*\]\s*-\s*\(\s*Label\s*-\s*(.+?)\s*\)\s*-\s*\[[^\]]*\]$`)
	tagDirGenreRe = regexp.MustCompile(`(?i)^\[[^\]]*\]\s*-\s*\(.*?\bCOMPLETE\s*-\s*(.+?)(?:\s+(?:19|20)\d\d)?\s*\)\s*-\s*\[[^\]]*\]$`)
	discRe        = regexp.MustCompile(`(?i)^(cd|disc|disk|dvd|vinyl|side|part)[\s_\-]*([0-9]{1,2}|[a-h])$`)
	nfoLabelRe    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:record\s*)?label(?:\s*name)?\s*(?:[.:]\s*)+(\S.*)$`)
	nfoCutRe      = regexp.MustCompile(`\s{2,}`)
	spaceRe       = regexp.MustCompile(`\s+`)
	// year tokens: 1998, (1998), 199x / 19xx (year unknown); glued to the source: CD1996, 3LP1999, VLS2001
	yearLikeRe = regexp.MustCompile(`(?i)^\(?((?:19|20)(?:\d\d|\dx|xx))\)?$`)
	srcYearRe  = regexp.MustCompile(`(?i)^(\d*x?[a-z]+?)((?:19|20)\d\d)$`)
	// _CLOSED marks a folder closed for uploads on the FTP; it is not part of any name
	closedRe    = regexp.MustCompile(`[ _]+CLOSED[ _]*$`)
	closedDirRe = regexp.MustCompile(`^[ _]*CLOSED[ _]*$`)
	countPrefRe = regexp.MustCompile(`(?i)^\d+x?`) // 3CD, 14CDS, 2xVinyl
	// zipscript dir of the FTP: -[100%]-[251.98MB in 46 files with 46 tracks - Rock 2007 201kbps]-[race won by x]-
	zipGenreRe = regexp.MustCompile(`^-\[100%\]-\[.*?\btracks? - (.+?)(?: (?:19|20)\d\d)?(?: \d+kbps.*)?\]`)
)

func pretty(s string) string { return prettyName(s) }

func prettyName(s string) string {
	return strings.TrimSpace(spaceRe.ReplaceAllString(strings.ReplaceAll(s, "_", " "), " "))
}

// Parse splits a directory name into its parts. Scene names look like
// Artist-Title-(CAT123)-WEB-2024-GROUP; plain names like "Artist - Title (2024)".
func Parse(name string) Info {
	var r Info
	if a, t, ok := strings.Cut(name, " - "); ok {
		r.Artist, r.Title = strings.TrimSpace(a), strings.TrimSpace(t)
		if m := plainYearRe.FindStringSubmatch(r.Title); m != nil {
			r.Year, _ = strconv.Atoi(m[1])
			r.Title = strings.TrimSpace(r.Title[:len(r.Title)-len(m[0])])
		}
		r.Artist = normArtist(r.Artist)
		return r
	}
	tok := tokens(name)
	// Yann.Tiersen.and.Bastard--Bastard-Tiersen-(1998)-diss: dots instead of underscores
	pretty := pretty
	if !strings.ContainsAny(name, "_ ") && strings.Count(name, ".") >= 2 {
		pretty = func(s string) string { return prettyName(strings.ReplaceAll(s, ".", " ")) }
	}
	if len(tok) < 3 {
		// Underworld_-_Moaner_(eMission): two parts with a clear separator (not 2024-09)
		if len(tok) == 2 && (strings.Contains(name, "_-_") || strings.Contains(name, "--")) {
			r.Artist, r.Title = normArtist(pretty(tok[0])), pretty(tok[1])
			return r
		}
		r.Title = pretty(name)
		return r
	}
	r.Artist, r.Title = pretty(tok[0]), pretty(tok[1])
	// the year sits before the group (…-2024-GRP), at the end (…-2024), or before a source/INT
	// and the group (…-2013-14CDS-JUST, …-1997-INT-DDZ)
	n := len(tok)
	yi := n
	for _, i := range []int{n - 2, n - 1, n - 3} {
		if i < 2 {
			continue
		}
		if y, src, ok := yearOf(tok[i]); ok {
			yi, r.Year = i, y
			if src != "" {
				r.Source = src
			}
			break
		}
	}
	switch yi {
	case n - 2:
		r.Group = tok[n-1]
	case n - 3:
		if s := source(tok[n-2]); s != "" {
			r.Source, r.Group = s, tok[n-1]
		} else {
			r.Group = tok[n-2] + "-" + tok[n-1] // INT-DDZ
		}
	}
	ci := -1
	for i := 2; i < len(tok); i++ {
		m := catParenRe.FindStringSubmatch(tok[i])
		if m == nil || yearLikeRe.MatchString(tok[i]) { // (1998) is the year
			continue
		}
		if s := source(m[1]); s != "" { // (WEB) is a source, not a catalog number
			r.Source = s
			continue
		}
		if !strings.ContainsAny(m[1], "0123456789") { // (Promo), (Advance)
			continue
		}
		r.Cat, ci = m[1], i
		// (MTRE003-Vinyl): catalog number and source in one pair of parentheses
		if j := strings.LastIndex(r.Cat, "-"); j > 0 {
			if s := source(r.Cat[j+1:]); s != "" {
				r.Cat, r.Source = r.Cat[:j], s
			}
		}
		break
	}
	if ci < 0 {
		for i := 2; i < yi; i++ {
			if catTokRe.MatchString(tok[i]) && !notCatRe.MatchString(tok[i]) {
				r.Cat, ci = tok[i], i
				break
			}
		}
	}
	// still none: maybe at the end of the title token, VA_-_Milkshake_EP_2_(MB011.2)-Vinyl-2008-TR
	inTitle := ""
	if ci < 0 {
		for i := 1; i < yi && i < len(tok); i++ {
			if m := catInTitleRe.FindStringSubmatch(tok[i]); m != nil && !notCatTitleRe.MatchString(m[1]) {
				inTitle = m[1]
				break
			}
		}
	}
	// Artist with a dash in the name (Franky_Carbon-e_and_NaeTek-Title-(CAT)): the title sits right
	// before the catalog number and everything in front of it is the artist.
	if ci > 2 && catParenRe.MatchString(tok[ci]) {
		r.Artist = pretty(strings.Join(tok[:ci-1], "-"))
		r.Title = pretty(tok[ci-1])
	}
	// No catalog number (VA-DJ-Kicks__Djrum-WEB-2026-GRP): the title runs up to the first source/tag token.
	if ci < 0 {
		e := 2
		for e < yi && e < len(tok) && source(tok[e]) == "" && !tagTokRe.MatchString(tok[e]) && langTags[tok[e]] == "" {
			e++
		}
		r.Title = pretty(strings.Join(tok[1:e], "-"))
	}
	from := 2
	if ci >= 0 {
		from = ci + 1
	}
	for i := from; i < yi && i < len(tok); i++ {
		if s := source(tok[i]); s != "" {
			r.Source = s
		}
	}
	if r.Source == "" && yi < len(tok) {
		if _, s, _ := yearOf(tok[yi]); s != "" {
			r.Source = s
		}
	}
	if inTitle != "" {
		r.Cat = inTitle
	}
	r.Artist = normArtist(r.Artist)
	return r
}

// tokens splits a scene name at its dashes; dashes inside parentheses belong to the token:
// (BC-07), (MT-RE001).
func tokens(name string) []string {
	masked := parenRe.ReplaceAllStringFunc(name, func(s string) string { return strings.ReplaceAll(s, "-", "\x00") })
	var tok []string
	for _, t := range strings.Split(masked, "-") {
		if t != "" {
			tok = append(tok, strings.ReplaceAll(t, "\x00", "-"))
		}
	}
	return tok
}

// yearOf reads a year token; 199x gives year 0 (unknown) but still marks the position.
func yearOf(tok string) (year int, src string, ok bool) {
	if m := yearLikeRe.FindStringSubmatch(tok); m != nil {
		year, _ = strconv.Atoi(m[1]) // 0 for 199x
		return year, "", true
	}
	if m := srcYearRe.FindStringSubmatch(tok); m != nil {
		if s := source(m[1]); s != "" {
			year, _ = strconv.Atoi(m[2])
			return year, s, true
		}
	}
	return 0, "", false
}

// ZipscriptGenre reads the genre from a zipscript dir like
// "-[100%]-[12.10MB in 3 files with 3 tracks - Brit Pop 2006 214kbps VBR]-[race won by x]-".
func ZipscriptGenre(dirName string) (string, bool) {
	if !strings.HasPrefix(dirName, "-[") {
		return "", false
	}
	if m := zipGenreRe.FindStringSubmatch(dirName); m != nil {
		return strings.TrimSpace(m[1]), true
	}
	return "", true // a zipscript dir without a genre: still not a real folder
}

// source reads "WEB", "Vinyl" or a combined token like "Promo_CDM" (-> "CDM").
func source(tok string) string {
	tok = strings.TrimSuffix(strings.TrimPrefix(tok, "("), ")")
	if sourceRe.MatchString(tok) {
		return strings.ToUpper(tok)
	}
	if c := countPrefRe.ReplaceAllString(tok, ""); c != tok && sourceRe.MatchString(c) { // 3CD, 2xVinyl
		return strings.ToUpper(c)
	}
	for _, part := range strings.Split(tok, "_") {
		if sourceRe.MatchString(part) {
			return strings.ToUpper(part)
		}
	}
	return ""
}

func normArtist(a string) string {
	switch strings.ToUpper(a) {
	case "VA", "V.A.", "V A", "VARIOUS":
		return "Various Artists"
	}
	return a
}

// IsClosedMarker: an (empty) folder named _CLOSED_ only says the parent is closed for uploads.
func IsClosedMarker(name string) bool { return closedDirRe.MatchString(name) }

// ArtistFolder reads an artist directory name: The_Doors -> "The Doors". A trailing "_CLOSED"
// marker (The_Clash_CLOSED) is not part of the name.
func ArtistFolder(name string) string {
	return prettyName(closedRe.ReplaceAllString(name, ""))
}

// LabelFolder reads a label directory name like Ninja_Tune_(ZEN) into ("Ninja Tune", "ZEN").
func LabelFolder(name string) (label, code string) {
	name = closedRe.ReplaceAllString(name, "")
	if m := labelDirRe.FindStringSubmatch(name); m != nil {
		return pretty(m[1]), m[2]
	}
	return pretty(name), ""
}

// TagDirLabel reads the label from a zipscript tag directory "[ZS] - ( Label - Foo ) - [ZS]".
func TagDirLabel(dirName string) (string, bool) {
	if m := tagDirRe.FindStringSubmatch(dirName); m != nil {
		if l := cleanLabel(m[1]); l != "" {
			return l, true
		}
	}
	return "", false
}

// TagDirGenre reads the genre from a zipscript status dir "[ZS] - ( 85MB 5F - COMPLETE - House 2019 ) - [ZS]".
func TagDirGenre(dirName string) (string, bool) {
	m := tagDirGenreRe.FindStringSubmatch(dirName)
	if m == nil {
		return "", false
	}
	g := strings.TrimSpace(m[1])
	if g == "" || strings.EqualFold(g, "unknown") || strings.EqualFold(g, "n/a") {
		return "", false
	}
	return g, true
}

// IsDisc reports whether a directory is a disc of a multi-disc release (CD1, Disc 2, ...).
func IsDisc(name string) bool {
	return discRe.MatchString(name)
}

// NFOLabel finds the "Label....: Foo" line in an NFO file (CP437).
func NFOLabel(data []byte) string {
	if len(data) > 64<<10 {
		data = data[:64<<10]
	}
	text, err := charmap.CodePage437.NewDecoder().Bytes(data)
	if err != nil {
		text = data
	}
	sc := bufio.NewScanner(bytes.NewReader(text))
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		m := nfoLabelRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		v := m[1]
		if loc := nfoCutRe.FindStringIndex(v); loc != nil {
			v = v[:loc[0]]
		}
		if l := cleanLabel(v); l != "" {
			return l
		}
	}
	return ""
}

func cleanLabel(v string) string {
	// strips dots, colons and NFO box drawing around the name, keeps "!K7" and "(UK)"
	v = strings.TrimFunc(v, func(r rune) bool {
		return !(isWord(r) || r == ')' || r == '!')
	})
	v = pretty(v)
	lv := strings.ToLower(v)
	switch lv {
	case "", "n/a", "na", "none", "unknown", "-", "--", "?", "tba", "various":
		return ""
	}
	if len(v) > 80 || strings.Contains(lv, "http") || strings.Contains(lv, "www.") {
		return ""
	}
	return v
}

func isWord(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 0x7f && r < 0x2500 || r > 0x259f
}
