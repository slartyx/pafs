package cover

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Facts about a label for label folders and label pages, always in English: MusicBrainz finds the
// label (by the catalog numbers of its releases, else by its name), its Wikidata entry names the
// logo and the English Wikipedia article; Discogs (only with a token) adds a profile, a logo and
// its link, and finds labels MusicBrainz does not know or knows without intro and logo (by the exact
// name).

type LabelInfo struct {
	Name           string   `json:"name"`
	Disambiguation string   `json:"disambiguation,omitempty"`
	Type           string   `json:"type,omitempty"` // Original Production, Imprint, Holding, ...
	Area           string   `json:"area,omitempty"`
	Begin          string   `json:"begin,omitempty"`
	End            string   `json:"end,omitempty"`
	LabelCode      int      `json:"labelCode,omitempty"` // the LC number
	Parent         string   `json:"parent,omitempty"`    // the parent label (Discogs)
	Genres         []string `json:"genres,omitempty"`
	Summary        *Text    `json:"summary,omitempty"`
	Links          []Link   `json:"links,omitempty"`
	MBID           string   `json:"mbid,omitempty"`
	Logo           string   `json:"-"` // the image URL of the logo, "" = none
}

// LabelQuery is what is known about a label: its name, the code of its label folder (may be empty)
// and catalog numbers of some of its releases.
type LabelQuery struct {
	Name, Code string
	Catnos     []string
}

// Label finds the facts and the logo of a label. nil, nil: not found. An error (ErrOnline) when
// MusicBrainz could not be asked: worth another try; the info then holds what Discogs knew by the
// name, if anything (MusicBrainz is often busy for a while).
func (o *Online) Label(ctx context.Context, q LabelQuery) (*LabelInfo, error) {
	q.Name = queryText(q.Name)
	if fold(q.Name) == "" {
		return nil, nil
	}
	mbid, mbErr := o.findLabel(ctx, q)
	info := &LabelInfo{Name: q.Name}
	found := false
	discogsID := ""
	var l struct {
		Name           string `json:"name"`
		Disambiguation string `json:"disambiguation"`
		Type           string `json:"type"`
		LabelCode      int    `json:"label-code"`
		Area           *struct {
			Name string `json:"name"`
		} `json:"area"`
		LifeSpan struct {
			Begin string `json:"begin"`
			End   string `json:"end"`
		} `json:"life-span"`
		Relations []mbRelation `json:"relations"`
		Genres    []mbGenre    `json:"genres"`
	}
	if mbid != "" {
		mbErr = o.api(ctx, "musicbrainz", o.MB+"/ws/2/label/"+url.PathEscape(mbid)+"?fmt=json&inc=url-rels+genres", &l)
	}
	if mbid != "" && mbErr == nil {
		found = true
		info = &LabelInfo{Name: l.Name, Disambiguation: l.Disambiguation, Type: l.Type, LabelCode: l.LabelCode,
			Begin: l.LifeSpan.Begin, End: l.LifeSpan.End, Genres: genres(l.Genres), Links: links(l.Relations), MBID: mbid}
		if l.Area != nil {
			info.Area = l.Area.Name
		}
		title, logo := o.wiki(ctx, l.Relations, true)
		info.Summary = o.wikipediaSummary(ctx, title)
		if logo != "" {
			info.Logo = o.Commons + "/wiki/Special:FilePath/" + url.PathEscape(strings.ReplaceAll(logo, " ", "_")) + "?width=500"
		}
		for _, r := range l.Relations {
			if m := discogsLabelRe.FindStringSubmatch(r.URL.Resource); m != nil {
				discogsID = m[1]
				break
			}
		}
	}
	if o.discogsToken() != "" {
		// not on MusicBrainz (or MusicBrainz busy), or an entry without intro and logo (the company
		// "Warp Records" beside the imprint "Warp"): Discogs by the name
		if discogsID == "" && (!found || info.Summary == nil && info.Logo == "") {
			discogsID = o.findDiscogsLabel(ctx, q.Name)
		}
		if discogsID != "" && o.discogsLabel(ctx, discogsID, info) {
			found = true
		}
	}
	if !found {
		return nil, mbErr
	}
	return info, mbErr
}

var discogsLabelRe = regexp.MustCompile(`^https?://(?:www\.)?discogs\.com/label/(\d+)`)

// findLabel: the MusicBrainz label of a release found by one of the catalog numbers (when the
// label of that release has the asked name), else the label that fits the name best (labelRank).
// "" when there is none.
func (o *Online) findLabel(ctx context.Context, q LabelQuery) (string, error) {
	// up to 3 catalog numbers in one search (MusicBrainz is often busy: as few requests as can be);
	// the exact catalog number and the label name decide, not the score
	var terms []string
	catnos := map[string]bool{}
	for i, c := range q.Catnos {
		if i == 3 {
			break
		}
		if c = catnoWithCode(queryText(c), q.Code); c != "" && !catnos[fold(c)] {
			catnos[fold(c)] = true
			terms = append(terms, `catno:"`+c+`"`)
		}
	}
	if len(terms) > 0 {
		var res struct {
			Releases []struct {
				LabelInfo []struct {
					Catno string `json:"catalog-number"`
					Label *struct {
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"label"`
				} `json:"label-info"`
			} `json:"releases"`
		}
		if err := o.api(ctx, "musicbrainz", o.MB+"/ws/2/release/?fmt=json&limit=10&query="+url.QueryEscape(strings.Join(terms, " OR ")), &res); err != nil {
			return "", err
		}
		for _, r := range res.Releases {
			for _, l := range r.LabelInfo {
				if l.Label != nil && catnos[fold(l.Catno)] && labelRank(l.Label.Name, q.Name) >= 0 {
					return l.Label.ID, nil
				}
			}
		}
	}
	var res struct {
		Labels []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Score int    `json:"score"`
		} `json:"labels"`
	}
	query := `label:"` + q.Name + `"`
	if core := labelCore(q.Name); fold(core) != "" && fold(core) != fold(q.Name) {
		query += ` OR label:"` + core + `"` // "Superstition" for "Superstition Recordings"
	}
	if err := o.api(ctx, "musicbrainz", o.MB+"/ws/2/label/?fmt=json&limit=10&query="+url.QueryEscape(query), &res); err != nil {
		return "", err
	}
	best, rank := "", -1
	for _, l := range res.Labels {
		if r := labelRank(l.Name, q.Name); r >= 0 && l.Score >= 50 && (rank < 0 || r < rank) {
			best, rank = l.ID, r
		}
	}
	return best, nil
}

// catnoWithCode: a catalog number of digits alone ("2905") gets the label code of the label
// folder in front ("SUPERSTITION 2905"), as the catalogues write it.
func catnoWithCode(c, code string) string {
	if c == "" || strings.IndexFunc(c, unicode.IsLetter) >= 0 {
		return c
	}
	if code, _, _ = strings.Cut(strings.Trim(code, "_"), "_"); code == "" {
		return c
	}
	return code + " " + c
}

// labelWords are left out when label names are compared: "Ninja Tune" is "Ninja Tune Records".
var labelWords = regexp.MustCompile(`(?i)\b(records|recordings|music|musik|label|ltd|limited|inc|gmbh|digital|productions)\b`)

// labelCore: a label name without the usual words ("Superstition Recordings" -> "Superstition").
func labelCore(s string) string {
	return strings.Join(strings.Fields(labelWords.ReplaceAllString(s, " ")), " ")
}

// labelRank: how well a found label name fits the asked one, lower is better: 0 the same name, 1 the
// asked name without the usual words ("Superstition" for "Superstition Recordings"), 2 the same
// core with other such words ("Superstition Records": often a namesake), -1 another label.
func labelRank(found, want string) int {
	f, core := fold(found), fold(labelCore(found))
	switch {
	case f == "":
		return -1
	case f == fold(want):
		return 0
	case f == fold(labelCore(want)):
		return 1
	case core != "" && core == fold(labelCore(want)):
		return 2
	}
	return -1
}

// findDiscogsLabel: the Discogs label that fits the asked name best (labelRank), searched by the
// name and by its core. Discogs numbers namesakes "Name (2)": those do not count. "" when there is
// none.
func (o *Online) findDiscogsLabel(ctx context.Context, name string) string {
	best, rank := "", -1
	for _, q := range []string{name, labelCore(name)} {
		if fold(q) == "" || rank >= 0 && rank <= 1 || q != name && fold(q) == fold(name) {
			continue
		}
		var res struct {
			Results []struct {
				ID    int64  `json:"id"`
				Title string `json:"title"`
			} `json:"results"`
		}
		params := url.Values{"type": {"label"}, "q": {q}, "per_page": {"10"}}
		if o.api(ctx, "discogs", o.Discogs+"/database/search?"+params.Encode(), &res, "Authorization", "Discogs token="+o.discogsToken()) != nil {
			break
		}
		for _, r := range res.Results {
			if discogsName(r.Title) != r.Title {
				continue // a numbered namesake
			}
			if k := labelRank(r.Title, name); k >= 0 && (rank < 0 || k < rank) {
				best, rank = strconv.FormatInt(r.ID, 10), k
			}
		}
	}
	return best
}

// discogsLabel adds what Discogs knows about a label: the profile when there is no other summary,
// the logo when Wikidata has none, the parent label and the link. false when it could not be asked.
func (o *Online) discogsLabel(ctx context.Context, id string, info *LabelInfo) bool {
	var l struct {
		Name    string `json:"name"`
		Profile string `json:"profile"`
		URI     string `json:"uri"`
		Images  []struct {
			Type string `json:"type"`
			URI  string `json:"uri"`
		} `json:"images"`
		Parent *struct {
			Name string `json:"name"`
		} `json:"parent_label"`
	}
	if o.api(ctx, "discogs", o.Discogs+"/labels/"+url.PathEscape(id), &l, "Authorization", "Discogs token="+o.discogsToken()) != nil {
		return false
	}
	if info.MBID == "" && l.Name != "" {
		info.Name = discogsName(l.Name)
	}
	if info.Summary == nil {
		if p := discogsText(l.Profile); p != "" {
			info.Summary = &Text{Text: p, Source: "discogs", URL: l.URI}
		}
	}
	if info.Logo == "" {
		for _, img := range l.Images {
			if img.URI != "" && (img.Type == "primary" || info.Logo == "") {
				info.Logo = img.URI
				if img.Type == "primary" {
					break
				}
			}
		}
	}
	if l.Parent != nil && l.Parent.Name != "" {
		info.Parent = discogsName(l.Parent.Name)
	}
	if u, err := url.Parse(l.URI); err == nil && strings.HasSuffix(u.Hostname(), "discogs.com") {
		info.Links = mergeLinks(info.Links, []Link{{Name: "discogs", URL: l.URI}})
	}
	return true
}

// discogsName: a Discogs name without the number of namesakes ("Kompakt (2)").
func discogsName(s string) string {
	if i := strings.LastIndex(s, " ("); i > 0 && strings.HasSuffix(s, ")") {
		if _, err := strconv.Atoi(s[i+2 : len(s)-1]); err == nil {
			return s[:i]
		}
	}
	return s
}

var (
	discogsNamed = regexp.MustCompile(`\[[almr]=([^\]]+)\]`)                  // [a=Artist], [l=Label]
	discogsRef   = regexp.MustCompile(`\[[almr]\d+\]`)                        // [a12345]: an id, nothing to show
	discogsURL   = regexp.MustCompile(`(?s)\[url(?:=[^\]]*)?\](.*?)\[/url\]`) // [url=…]text[/url]
	discogsStyle = regexp.MustCompile(`\[/?[biu]\]`)
)

// discogsText makes a Discogs profile plain text: its markup goes, and only the first paragraphs
// are kept (profiles often end with addresses and notes).
func discogsText(s string) string {
	s = discogsNamed.ReplaceAllStringFunc(s, func(m string) string { return discogsName(discogsNamed.FindStringSubmatch(m)[1]) })
	s = discogsRef.ReplaceAllString(s, "")
	s = discogsURL.ReplaceAllString(s, "$1")
	s = discogsStyle.ReplaceAllString(s, "")
	var out []string
	n := 0
	for _, p := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		p = strings.Join(strings.Fields(p), " ")
		if p == "" {
			continue
		}
		if n > 0 && n+len(p) > 900 {
			break
		}
		out = append(out, p)
		n += len(p)
		if n >= 300 {
			break
		}
	}
	return strings.Join(out, " ")
}

// Logo downloads a logo the label facts named. nil data, nil error: it is not there (any more).
func (o *Online) Logo(ctx context.Context, raw string) ([]byte, error) {
	return o.image(ctx, raw)
}
