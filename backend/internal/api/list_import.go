package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"unicode"

	"plainaudiofs/internal/cover"
	"plainaudiofs/internal/normalize"
)

// A list import: the user pastes the text of a page with a list (a year-end chart, a shop's top
// ten) as it was copied, with menus and all. Lines like "Artist – Title" or two lines in a row
// (artist, then title) become candidates; those found in the collection – as a release or a
// track – come back in the list's order, with the tracks to save as a playlist. Text that names
// nothing in the collection drops out by itself, so nothing needs to be prepared by hand.

const (
	importMaxCandidates = 4000
	importMaxTrackRows  = 200000
)

type listEntry struct {
	Line   int // 1-based line of the text
	Artist string
	Title  string
	Sep    bool // one line with a separator (or quotes): a real entry, listed as missing if not found
}

var (
	importNumber = regexp.MustCompile(`^(?:#?\d{1,3}[.):]?|[•*·▪►-])\s+`)
	importSep    = regexp.MustCompile(`\s+(?:-{1,2}|–|—)\s+|\s?[–—]\s?`)
	importQuoted = regexp.MustCompile(`^(.+?)\s+["“„'‘‚«](.+)["”“'’‘»]$`)
	importName   = regexp.MustCompile(`(?i)\b(best|top)\b.*\b(19|20)\d{2}\b|\b(19|20)\d{2}\b.*\b(best|top)\b`)
	artistSplit  = regexp.MustCompile(`(?i)\s+(?:&|and|x|vs\.?|feat\.?|ft\.?|featuring|with)\s+|,\s+`)
)

// parseList finds the candidates in a pasted text, in order.
func parseList(text string) []listEntry {
	var lines []string
	var nums []int
	for i, l := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		l = strings.TrimSpace(importNumber.ReplaceAllString(strings.TrimSpace(l), ""))
		if n := len([]rune(l)); n < 2 || n > 200 || !hasLetter(l) {
			continue
		}
		lines = append(lines, l)
		nums = append(nums, i+1)
	}
	var out []listEntry
	sep := make([]bool, len(lines))
	for i, l := range lines {
		if a, t, ok := splitEntry(l); ok {
			sep[i] = true
			out = append(out, listEntry{Line: nums[i], Artist: a, Title: t, Sep: true})
		}
	}
	// artist on one line, title on the next
	for i := 0; i+1 < len(lines); i++ {
		if !sep[i] && !sep[i+1] {
			out = append(out, listEntry{Line: nums[i], Artist: lines[i], Title: lines[i+1]})
		}
	}
	// back into the text's order (stable: the one-line entry first)
	sortStable(out)
	if len(out) > importMaxCandidates {
		out = out[:importMaxCandidates]
	}
	return out
}

func sortStable(w []listEntry) {
	for i := 1; i < len(w); i++ {
		for j := i; j > 0 && w[j].Line < w[j-1].Line; j-- {
			w[j], w[j-1] = w[j-1], w[j]
		}
	}
}

func hasLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// splitEntry: "Artist - Title", "Artist – Title", "Artist 'Title'".
func splitEntry(l string) (artist, title string, ok bool) {
	if loc := importSep.FindStringIndex(l); loc != nil && loc[0] > 0 && loc[1] < len(l) {
		artist, title = strings.TrimSpace(l[:loc[0]]), strings.TrimSpace(l[loc[1]:])
	} else if m := importQuoted.FindStringSubmatch(l); m != nil {
		artist, title = strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
	}
	title = strings.Trim(title, `"“”'‘’«»`)
	return artist, title, artist != "" && title != "" && hasLetter(artist) && hasLetter(title)
}

// listName: a heading of the text that names a year's best ("The Best Albums of 2024"), else a
// plain name.
func listName(text string) string {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if n := len([]rune(l)); n > 0 && n <= 120 && importName.MatchString(l) {
			return l
		}
	}
	return "imported list"
}

// artistKeys: the artist's key and those of its first name in a collaboration ("A & B": also A).
func artistKeys(a string) []string {
	keys := []string{normalize.SameKey(a)}
	if parts := artistSplit.Split(a, -1); len(parts) > 1 {
		if k := normalize.SameKey(parts[0]); k != "" && k != keys[0] {
			keys = append(keys, k)
		}
	}
	return keys
}

var vaKeys = map[string]bool{"va": true, "various": true, "variousartists": true, "vvaa": true, "variousartist": true}

var trailingWords = map[string]bool{"ep": true, "lp": true, "album": true, "single": true}

// titleKeys: letters and digits of the title, as it is and without bracketed parts and words
// like EP at the end ("Hydro (Shitkatapult)", "Hydro EP" and "Hydro" meet).
func titleKeys(t string) []string {
	clean := cover.CleanTitle(t)
	bare := strings.TrimSpace(importBrackets.ReplaceAllString(clean, " "))
	words := strings.Fields(normalize.Fold(bare))
	for len(words) > 1 && trailingWords[strings.Trim(words[len(words)-1], ".")] {
		words = words[:len(words)-1]
	}
	var keys []string
	for _, s := range []string{clean, bare, strings.Join(words, " ")} {
		if k := alnum(s); k != "" && !hasString(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// fileTitle: the title in a file name taken as the title (no tags): number-artist-title
var fileTitle = regexp.MustCompile(`^\d{1,3}\s?-[^-]+-\s?(.+)$`)

var importBrackets = regexp.MustCompile(`[\(\[][^\)\]]*[\)\]]`)

func alnum(s string) string {
	var b strings.Builder
	for _, r := range normalize.Fold(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hasString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func sameTitleKeys(a, b []string) bool {
	for _, x := range a {
		if hasString(b, x) {
			return true
		}
	}
	return false
}

type importHit struct {
	Line    int     `json:"line"`
	Entry   string  `json:"entry"`
	Release *Folder `json:"release,omitempty"`
	Track   *Track  `json:"track,omitempty"`
}

type missingEntry struct {
	Artist string `json:"artist"`
	Title  string `json:"title"`
}

type importResult struct {
	Name     string         `json:"name"`
	Found    []importHit    `json:"found"`
	Missing  []missingEntry `json:"missing"`
	TrackIDs []int64        `json:"trackIds"`
}

// importList: POST /api/playlists/import {text} matches the text against the collection.
func (s *Server) importList(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil || strings.TrimSpace(req.Text) == "" {
		fail(w, 400, "expected {text}")
		return
	}
	res, err := s.matchList(r.Context(), req.Text)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

type relRow struct {
	id    int64
	key   string // the artist's key
	title []string
}

// matchEntries finds the entries in the collection: per entry a release id, else a track id
// (0: not found).
func (s *Server) matchEntries(ctx context.Context, cands []listEntry) (relOf, trackOf []int64, err error) {
	keySet := map[string]bool{}
	for k := range vaKeys {
		keySet[k] = true
	}
	for _, c := range cands {
		for _, k := range artistKeys(c.Artist) {
			keySet[k] = true
		}
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	// the releases of the artists the text names
	rows, err := s.pool.Query(ctx, `SELECT f.id, a.name_key, coalesce(f.rel_title, f.name) FROM folders f
		JOIN artists a ON a.id = f.artist_id WHERE f.is_release AND a.name_key = ANY($1) ORDER BY f.id`, keys)
	if err != nil {
		return nil, nil, err
	}
	rels := map[string][]relRow{}
	known := map[string]bool{} // artists with releases here
	for rows.Next() {
		var x relRow
		var t string
		if err := rows.Scan(&x.id, &x.key, &t); err != nil {
			rows.Close()
			return nil, nil, err
		}
		x.title = titleKeys(t)
		if vaKeys[x.key] {
			x.key = "va"
		}
		rels[x.key] = append(rels[x.key], x)
		known[x.key] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	findRelease := func(c listEntry) int64 {
		tk := titleKeys(c.Title)
		for _, k := range artistKeys(c.Artist) {
			if vaKeys[k] {
				k = "va"
			}
			for _, x := range rels[k] {
				if sameTitleKeys(x.title, tk) {
					return x.id
				}
			}
		}
		return 0
	}

	// first the releases; what is left and names a known artist may be a track
	relOf = make([]int64, len(cands))
	var trackArtists []string
	for i, c := range cands {
		relOf[i] = findRelease(c)
		if relOf[i] == 0 {
			for _, k := range artistKeys(c.Artist) {
				if known[k] && !vaKeys[k] && !hasString(trackArtists, k) {
					trackArtists = append(trackArtists, k)
				}
			}
		}
	}
	type trackRow struct {
		id    int64
		title []string
	}
	tracks := map[string][]trackRow{}
	if len(trackArtists) > 0 {
		// the tracks of their releases, those in disc dirs too
		rows, err := s.pool.Query(ctx, `WITH r AS (SELECT f.id, a.name_key FROM artists a
				JOIN folders f ON f.artist_id = a.id AND f.is_release WHERE a.name_key = ANY($1)),
			d AS (SELECT id, name_key FROM r UNION ALL SELECT c.id, r.name_key FROM r JOIN folders c ON c.parent_id = r.id AND c.is_disc)
			SELECT t.id, d.name_key, t.title FROM d JOIN tracks t ON t.folder_id = d.id ORDER BY t.id LIMIT $2`,
			trackArtists, importMaxTrackRows)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var id int64
			var k, t string
			if err := rows.Scan(&id, &k, &t); err != nil {
				rows.Close()
				return nil, nil, err
			}
			tk := titleKeys(t)
			if m := fileTitle.FindStringSubmatch(t); m != nil { // no tags: "102-kraftwerk-spacelab"
				tk = append(tk, titleKeys(m[1])...)
			}
			tracks[k] = append(tracks[k], trackRow{id, tk})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	trackOf = make([]int64, len(cands))
	for i, c := range cands {
		if relOf[i] != 0 {
			continue
		}
		tk := titleKeys(c.Title)
	next:
		for _, k := range artistKeys(c.Artist) {
			for _, t := range tracks[k] {
				if sameTitleKeys(t.title, tk) {
					trackOf[i] = t.id
					break next
				}
			}
		}
	}
	return relOf, trackOf, nil
}

func (s *Server) matchList(ctx context.Context, text string) (importResult, error) {
	res := importResult{Name: listName(text), Found: []importHit{}, Missing: []missingEntry{}, TrackIDs: []int64{}}
	cands := parseList(text)
	relOf, trackOf, err := s.matchEntries(ctx, cands)
	if err != nil {
		return res, err
	}

	// one hit per entry and per release or track, in the text's order
	var relIDs, trackIDs []int64
	seen := map[int64]bool{}
	seenTrack := map[int64]bool{}
	type hit struct {
		c     listEntry
		rel   int64
		track int64
	}
	var hits []hit
	for i, c := range cands {
		switch {
		case relOf[i] != 0 && !seen[relOf[i]]:
			seen[relOf[i]] = true
			relIDs = append(relIDs, relOf[i])
			hits = append(hits, hit{c: c, rel: relOf[i]})
		case trackOf[i] != 0 && !seenTrack[trackOf[i]]:
			seenTrack[trackOf[i]] = true
			trackIDs = append(trackIDs, trackOf[i])
			hits = append(hits, hit{c: c, track: trackOf[i]})
		case relOf[i] == 0 && trackOf[i] == 0 && c.Sep:
			res.Missing = append(res.Missing, missingEntry{c.Artist, c.Title})
		}
	}
	if len(hits) == 0 {
		return res, nil
	}
	folders := map[int64]Folder{}
	if len(relIDs) > 0 {
		fs, err := s.queryFolders(ctx, `WHERE f.id = ANY($1)`, relIDs)
		if err != nil {
			return res, err
		}
		for _, f := range fs {
			folders[f.ID] = f
		}
	}
	found := map[int64]Track{}
	if len(trackIDs) > 0 {
		ts, err := s.queryTracks(ctx, `WHERE t.id = ANY($1)`, trackIDs)
		if err != nil {
			return res, err
		}
		for _, t := range ts {
			found[t.ID] = t
		}
	}
	// the tracks to save: a release's tracks where it stands in the list
	relTracks := map[int64][]int64{}
	if len(relIDs) > 0 {
		ts, err := s.releaseTracks(ctx, relIDs)
		if err != nil {
			return res, err
		}
		for _, t := range ts {
			relTracks[t.ReleaseID] = append(relTracks[t.ReleaseID], t.ID)
		}
	}
	for _, h := range hits {
		e := importHit{Line: h.c.Line, Entry: h.c.Artist + " – " + h.c.Title}
		if h.rel != 0 {
			f, ok := folders[h.rel]
			if !ok {
				continue
			}
			e.Release = &f
			res.TrackIDs = append(res.TrackIDs, relTracks[h.rel]...)
		} else {
			t, ok := found[h.track]
			if !ok {
				continue
			}
			e.Track = &t
			res.TrackIDs = append(res.TrackIDs, t.ID)
		}
		res.Found = append(res.Found, e)
	}
	if len(res.TrackIDs) > maxPlaylistTracks {
		res.TrackIDs = res.TrackIDs[:maxPlaylistTracks]
	}
	return res, nil
}
