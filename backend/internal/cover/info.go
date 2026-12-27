package cover

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Facts about a release and its artist for the release view, always in English: MusicBrainz finds
// the release (dates, labels, genres, links) and its artist; the intros come from the English
// Wikipedia (through the Wikidata links of MusicBrainz), else from Last.fm when a key is set.

type Info struct {
	Album  *AlbumInfo  `json:"album,omitempty"`
	Artist *ArtistInfo `json:"artist,omitempty"`
}

type AlbumInfo struct {
	Title     string   `json:"title"`
	Date      string   `json:"date,omitempty"`
	FirstDate string   `json:"firstDate,omitempty"` // of the release group (the first edition)
	Type      string   `json:"type,omitempty"`      // Album, EP, Single, ...
	Country   string   `json:"country,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Genres    []string `json:"genres,omitempty"`
	Summary   *Text    `json:"summary,omitempty"`
	Links     []Link   `json:"links,omitempty"`
	MBID      string   `json:"mbid,omitempty"`
}

type ArtistInfo struct {
	Name           string   `json:"name"`
	Disambiguation string   `json:"disambiguation,omitempty"`
	Type           string   `json:"type,omitempty"` // Person, Group, ...
	Area           string   `json:"area,omitempty"`
	Begin          string   `json:"begin,omitempty"`
	End            string   `json:"end,omitempty"`
	Genres         []string `json:"genres,omitempty"`
	Summary        *Text    `json:"summary,omitempty"`
	Links          []Link   `json:"links,omitempty"`
	MBID           string   `json:"mbid,omitempty"`
}

// Text is an intro with where it is from.
type Text struct {
	Text   string `json:"text"`
	Source string `json:"source"` // wikipedia, last.fm
	URL    string `json:"url,omitempty"`
}

type Link struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type mbRelation struct {
	Type string `json:"type"`
	URL  struct {
		Resource string `json:"resource"`
	} `json:"url"`
}

type mbGenre struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type mbCredit struct {
	Artist struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"artist"`
}

// Info finds the facts of a release. ref is what the cover lookup found, when it was MusicBrainz
// ("<release id>" or "rg:<release group id>"); compilation leaves the artist out. nil, nil: not
// found. ErrOnline when MusicBrainz could not be asked.
func (o *Online) Info(ctx context.Context, q Query, ref string, compilation bool) (*Info, error) {
	q = Query{Artist: queryText(q.Artist), Title: queryText(q.Title), Catno: queryText(q.Catno)}
	relID, rgID := "", ""
	switch {
	case strings.HasPrefix(ref, "rg:"):
		rgID = strings.TrimPrefix(ref, "rg:")
	case isMBID(ref):
		relID = ref
	default:
		var err error
		if relID, err = o.findRelease(ctx, q); err != nil {
			return nil, err
		}
	}
	info := &Info{}
	var credits []mbCredit
	if relID != "" {
		var rel struct {
			Title     string `json:"title"`
			Date      string `json:"date"`
			Country   string `json:"country"`
			LabelInfo []struct {
				Label *struct {
					Name string `json:"name"`
				} `json:"label"`
			} `json:"label-info"`
			Credits      []mbCredit `json:"artist-credit"`
			ReleaseGroup struct {
				ID string `json:"id"`
			} `json:"release-group"`
			Relations []mbRelation `json:"relations"`
			Genres    []mbGenre    `json:"genres"`
		}
		if err := o.api(ctx, "musicbrainz", o.MB+"/ws/2/release/"+url.PathEscape(relID)+"?fmt=json&inc=artists+labels+release-groups+url-rels+genres", &rel); err != nil {
			return nil, err
		}
		a := &AlbumInfo{Title: rel.Title, Date: rel.Date, Country: rel.Country, Genres: genres(rel.Genres), Links: links(rel.Relations), MBID: relID}
		for _, l := range rel.LabelInfo {
			if l.Label != nil && l.Label.Name != "" && !slices.Contains(a.Labels, l.Label.Name) {
				a.Labels = append(a.Labels, l.Label.Name)
			}
		}
		info.Album, credits, rgID = a, rel.Credits, rel.ReleaseGroup.ID
	}
	if rgID == "" && info.Album == nil {
		return nil, nil // MusicBrainz does not know it
	}
	if rgID != "" {
		var rg struct {
			Title     string       `json:"title"`
			FirstDate string       `json:"first-release-date"`
			Type      string       `json:"primary-type"`
			Credits   []mbCredit   `json:"artist-credit"`
			Relations []mbRelation `json:"relations"`
			Genres    []mbGenre    `json:"genres"`
		}
		if err := o.api(ctx, "musicbrainz", o.MB+"/ws/2/release-group/"+url.PathEscape(rgID)+"?fmt=json&inc=artists+url-rels+genres", &rg); err == nil {
			if info.Album == nil {
				info.Album = &AlbumInfo{Title: rg.Title}
			}
			a := info.Album
			a.FirstDate, a.Type = rg.FirstDate, rg.Type
			if len(a.Genres) == 0 {
				a.Genres = genres(rg.Genres)
			}
			a.Links = mergeLinks(a.Links, links(rg.Relations))
			a.Summary = o.wikiSummary(ctx, rg.Relations)
			if len(credits) == 0 {
				credits = rg.Credits
			}
		}
	}
	if info.Album != nil && info.Album.Summary == nil && q.Artist != "" {
		info.Album.Summary = o.lastFM(ctx, "album.getinfo", url.Values{"artist": {q.Artist}, "album": {info.Album.Title}}, "album", "wiki")
	}

	if !compilation && len(credits) > 0 && credits[0].Artist.ID != "" {
		var ar struct {
			Name           string `json:"name"`
			Disambiguation string `json:"disambiguation"`
			Type           string `json:"type"`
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
		id := credits[0].Artist.ID
		if err := o.api(ctx, "musicbrainz", o.MB+"/ws/2/artist/"+url.PathEscape(id)+"?fmt=json&inc=url-rels+genres", &ar); err == nil {
			a := &ArtistInfo{Name: ar.Name, Disambiguation: ar.Disambiguation, Type: ar.Type, Begin: ar.LifeSpan.Begin, End: ar.LifeSpan.End,
				Genres: genres(ar.Genres), Links: links(ar.Relations), MBID: id}
			if ar.Area != nil {
				a.Area = ar.Area.Name
			}
			a.Summary = o.wikiSummary(ctx, ar.Relations)
			if a.Summary == nil {
				a.Summary = o.lastFM(ctx, "artist.getinfo", url.Values{"artist": {ar.Name}}, "artist", "bio")
			}
			info.Artist = a
		}
	}
	return info, nil
}

var mbidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func isMBID(s string) bool { return mbidRe.MatchString(s) }

// findRelease: the MusicBrainz release by catalog number and artist, else by title and artist
// (like the cover search). "" when there is none.
func (o *Online) findRelease(ctx context.Context, q Query) (string, error) {
	type release struct {
		ID        string `json:"id"`
		Score     int    `json:"score"`
		Title     string `json:"title"`
		LabelInfo []struct {
			Catno string `json:"catalog-number"`
		} `json:"label-info"`
	}
	search := func(query string, match func(release) bool) (string, error) {
		var res struct {
			Releases []release `json:"releases"`
		}
		if err := o.api(ctx, "musicbrainz", o.MB+"/ws/2/release/?fmt=json&limit=8&query="+url.QueryEscape(query), &res); err != nil {
			return "", err
		}
		for _, r := range res.Releases {
			if r.Score >= minScore && match(r) {
				return r.ID, nil
			}
		}
		return "", nil
	}
	artist := ""
	if q.Artist != "" {
		artist = ` AND artist:"` + q.Artist + `"`
	}
	if q.Catno != "" {
		id, err := search(`catno:"`+q.Catno+`"`+artist, func(r release) bool {
			for _, l := range r.LabelInfo {
				if fold(l.Catno) == fold(q.Catno) {
					return catnoFits(r.Title, q)
				}
			}
			return false
		})
		if err != nil || id != "" {
			return id, err
		}
	}
	if q.Title == "" {
		return "", nil
	}
	return search(`release:"`+q.Title+`"`+artist, func(r release) bool { return sameTitle(r.Title, q.Title) })
}

// wikiSummary: the intro of the English Wikipedia article a MusicBrainz entity links to (through
// Wikidata, or a direct English Wikipedia link). nil when there is none or it cannot be fetched.
func (o *Online) wikiSummary(ctx context.Context, rels []mbRelation) *Text {
	title, _ := o.wiki(ctx, rels, false)
	return o.wikipediaSummary(ctx, title)
}

// wiki: the title of the English Wikipedia article a MusicBrainz entity links to (directly or
// through Wikidata) and, when logo is set, the Wikimedia Commons file of its logo (Wikidata P154).
func (o *Online) wiki(ctx context.Context, rels []mbRelation, logo bool) (title, logoFile string) {
	q := ""
	for _, r := range rels {
		u, err := url.Parse(r.URL.Resource)
		if err != nil {
			continue
		}
		switch {
		case r.Type == "wikipedia" && u.Hostname() == "en.wikipedia.org" && strings.HasPrefix(u.Path, "/wiki/"):
			title = strings.TrimPrefix(u.Path, "/wiki/")
		case r.Type == "wikidata" && strings.HasPrefix(u.Path, "/wiki/Q"):
			q = strings.TrimPrefix(u.Path, "/wiki/")
		}
	}
	if q == "" || (title != "" && !logo) {
		return title, ""
	}
	var res struct {
		Entities map[string]struct {
			Sitelinks map[string]struct {
				Title string `json:"title"`
			} `json:"sitelinks"`
			Claims map[string][]struct {
				Mainsnak struct {
					Datavalue struct {
						Value any `json:"value"`
					} `json:"datavalue"`
				} `json:"mainsnak"`
			} `json:"claims"`
		} `json:"entities"`
	}
	if o.api(ctx, "wikidata", o.Wikidata+"/wiki/Special:EntityData/"+url.PathEscape(q)+".json", &res) != nil {
		return title, ""
	}
	e := res.Entities[q]
	if title == "" {
		title = e.Sitelinks["enwiki"].Title
	}
	if logo {
		for _, c := range e.Claims["P154"] { // logo image
			if f, ok := c.Mainsnak.Datavalue.Value.(string); ok && f != "" {
				return title, f
			}
		}
	}
	return title, ""
}

// wikipediaSummary: the intro of an English Wikipedia article; nil when there is none.
func (o *Online) wikipediaSummary(ctx context.Context, title string) *Text {
	if title == "" {
		return nil
	}
	var sum struct {
		Type    string `json:"type"`
		Extract string `json:"extract"`
		URLs    struct {
			Desktop struct {
				Page string `json:"page"`
			} `json:"desktop"`
		} `json:"content_urls"`
	}
	t := strings.ReplaceAll(title, " ", "_")
	if o.api(ctx, "wikipedia", o.Wikipedia+"/api/rest_v1/page/summary/"+url.PathEscape(t), &sum) != nil || sum.Type == "disambiguation" || sum.Extract == "" {
		return nil
	}
	return &Text{Text: sum.Extract, Source: "wikipedia", URL: sum.URLs.Desktop.Page}
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

// lastFM asks Last.fm (only with a key) for the summary of an artist (bio) or album (wiki).
func (o *Online) lastFM(ctx context.Context, method string, params url.Values, kind, field string) *Text {
	_, _, key := o.keys()
	if key == "" {
		return nil
	}
	params.Set("method", method)
	params.Set("api_key", key)
	params.Set("format", "json")
	params.Set("autocorrect", "1")
	params.Set("lang", "en")
	var res map[string]struct {
		URL  string                    `json:"url"`
		Bio  *struct{ Summary string } `json:"bio"`
		Wiki *struct{ Summary string } `json:"wiki"`
	}
	if o.api(ctx, "lastfm", o.LastFM+"/2.0/?"+params.Encode(), &res) != nil {
		return nil
	}
	e := res[kind]
	s := ""
	switch {
	case field == "bio" && e.Bio != nil:
		s = e.Bio.Summary
	case field == "wiki" && e.Wiki != nil:
		s = e.Wiki.Summary
	}
	// the summary ends with a link "Read more on Last.fm"
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(htmlTag.ReplaceAllString(s, "")), "Read more on Last.fm"))
	s = strings.TrimSpace(strings.TrimSuffix(s, "."))
	if s == "" {
		return nil
	}
	return &Text{Text: s + ".", Source: "last.fm", URL: e.URL}
}

func genres(g []mbGenre) []string {
	slices.SortStableFunc(g, func(a, b mbGenre) int { return b.Count - a.Count })
	var out []string
	for _, x := range g {
		if len(out) == 5 {
			break
		}
		out = append(out, x.Name)
	}
	return out
}

// linkNames: the sites worth a link, by host
var linkNames = []struct{ host, name string }{
	{"en.wikipedia.org", "wikipedia"}, {"discogs.com", "discogs"}, {"bandcamp.com", "bandcamp"}, {"allmusic.com", "allmusic"},
	{"last.fm", "last.fm"}, {"soundcloud.com", "soundcloud"}, {"youtube.com", "youtube"}, {"beatport.com", "beatport"},
	{"residentadvisor.net", "resident advisor"}, {"ra.co", "resident advisor"}, {"instagram.com", "instagram"},
	{"spotify.com", "spotify"}, {"deezer.com", "deezer"}, {"music.apple.com", "apple music"},
}

func links(rels []mbRelation) []Link {
	var out []Link
	for _, r := range rels {
		u, err := url.Parse(r.URL.Resource)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			continue
		}
		h := strings.TrimPrefix(u.Hostname(), "www.")
		name := ""
		if r.Type == "official homepage" {
			name = "website"
		}
		for _, l := range linkNames {
			if h == l.host || strings.HasSuffix(h, "."+l.host) {
				name = l.name
				break
			}
		}
		if name != "" {
			out = mergeLinks(out, []Link{{Name: name, URL: u.String()}})
		}
	}
	return out
}

// mergeLinks adds the links whose name is not there yet (one per site), at most ten.
func mergeLinks(a, b []Link) []Link {
	for _, l := range b {
		if len(a) < 10 && !slices.ContainsFunc(a, func(x Link) bool { return x.Name == l.Name }) {
			a = append(a, l)
		}
	}
	return a
}
