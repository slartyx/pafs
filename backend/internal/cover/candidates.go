package cover

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Candidate is a cover a source offers for a release, for the admin to pick another cover: only
// the image URL, nothing is downloaded yet.
type Candidate struct {
	Source string `json:"source"` // musicbrainz, deezer, itunes, discogs
	Ref    string `json:"ref"`    // like the ref of Find: "<mbid>", "rg:<id>", "deezer:<id>", ...
	Title  string `json:"title"`  // what the source calls the release
	URL    string `json:"-"`
}

const perSource = 6

// Candidates asks every source for covers of the release, with looser matching than Find (the
// admin picks): the titles must fit, the artist may differ. Sources that fail are skipped; the
// error is only returned when no source answered at all.
func (o *Online) Candidates(ctx context.Context, q Query) ([]Candidate, error) {
	q = Query{Artist: queryText(q.Artist), Title: queryText(q.Title), Catno: queryText(q.Catno)}
	if q.Title == "" && q.Catno == "" {
		return nil, nil
	}
	var all []Candidate
	seen := map[string]bool{} // the catalog number and the title search find the same releases
	var failed error
	answered := false
	sources, discogsToken, _ := o.keys()
	for _, src := range sources {
		var list func(context.Context, Query) ([]Candidate, error)
		switch src {
		case "musicbrainz":
			list = o.musicBrainzList
		case "deezer":
			list = o.deezerList
		case "itunes":
			list = o.iTunesList
		case "discogs":
			if discogsToken == "" {
				continue
			}
			list = o.discogsList
		default:
			continue
		}
		c, err := list(ctx, q)
		if ctx.Err() != nil {
			return all, ctx.Err()
		}
		if err != nil {
			failed = err
			continue
		}
		answered = true
		for _, x := range c {
			if !seen[x.Ref] {
				seen[x.Ref] = true
				all = append(all, x)
			}
		}
	}
	if !answered && failed != nil {
		return nil, failed
	}
	return all, nil
}

// Image downloads a candidate (only from the known image hosts). nil, nil: it has none.
func (o *Online) Image(ctx context.Context, c Candidate) ([]byte, error) {
	if c.URL == "" {
		return nil, errors.New("no image url")
	}
	return o.image(ctx, c.URL)
}

func (o *Online) musicBrainzList(ctx context.Context, q Query) ([]Candidate, error) {
	type release struct {
		ID           string `json:"id"`
		Score        int    `json:"score"`
		Title        string `json:"title"`
		Date         string `json:"date"`
		Country      string `json:"country"`
		ReleaseGroup struct {
			ID string `json:"id"`
		} `json:"release-group"`
	}
	artist := ""
	if q.Artist != "" {
		artist = ` AND artist:"` + q.Artist + `"`
	}
	var out []Candidate
	groups := map[string]bool{}
	add := func(query string, match func(release) bool) error {
		var res struct {
			Releases []release `json:"releases"`
		}
		if err := o.api(ctx, "musicbrainz", o.MB+"/ws/2/release/?fmt=json&limit=10&query="+url.QueryEscape(query), &res); err != nil {
			return err
		}
		for _, r := range res.Releases {
			if r.Score < minScore || !match(r) || len(out) >= perSource {
				continue
			}
			if g := r.ReleaseGroup.ID; g != "" && !groups[g] {
				groups[g] = true
				out = append(out, Candidate{Source: "musicbrainz", Ref: "rg:" + g, Title: r.Title + " (release group)",
					URL: o.CAA + "/release-group/" + url.PathEscape(g) + "/front-500"})
			}
			label := strings.TrimSpace(r.Title + " " + strings.TrimSpace(r.Date+" "+r.Country))
			out = append(out, Candidate{Source: "musicbrainz", Ref: r.ID, Title: label, URL: o.CAA + "/release/" + url.PathEscape(r.ID) + "/front-500"})
		}
		return nil
	}
	if q.Catno != "" {
		if err := add(`catno:"`+q.Catno+`"`+artist, func(release) bool { return true }); err != nil {
			return nil, err
		}
	}
	if q.Title != "" {
		if err := add(`release:"`+q.Title+`"`+artist, func(r release) bool { return sameTitle(r.Title, q.Title) }); err != nil && len(out) == 0 {
			return nil, err
		}
	}
	return out, nil
}

func (o *Online) deezerList(ctx context.Context, q Query) ([]Candidate, error) {
	if q.Title == "" {
		return nil, nil
	}
	term := `album:"` + q.Title + `"`
	if q.Artist != "" {
		term = `artist:"` + q.Artist + `" ` + term
	}
	var res struct {
		Data []struct {
			ID      int64  `json:"id"`
			Title   string `json:"title"`
			CoverXL string `json:"cover_xl"`
			Cover   string `json:"cover_big"`
			Artist  struct {
				Name string `json:"name"`
			} `json:"artist"`
		} `json:"data"`
	}
	if err := o.api(ctx, "deezer", o.Deezer+"/search/album?limit=10&q="+url.QueryEscape(term), &res); err != nil {
		return nil, err
	}
	var out []Candidate
	for _, a := range res.Data {
		if sameTitle(a.Title, q.Title) && len(out) < perSource {
			out = append(out, Candidate{Source: "deezer", Ref: "deezer:" + strconv.FormatInt(a.ID, 10), Title: a.Artist.Name + " - " + a.Title,
				URL: firstOf(a.CoverXL, a.Cover)})
		}
	}
	return out, nil
}

func (o *Online) iTunesList(ctx context.Context, q Query) ([]Candidate, error) {
	if q.Title == "" {
		return nil, nil
	}
	var res struct {
		Results []struct {
			ID      int64  `json:"collectionId"`
			Name    string `json:"collectionName"`
			Artist  string `json:"artistName"`
			Artwork string `json:"artworkUrl100"`
		} `json:"results"`
	}
	term := strings.TrimSpace(q.Artist + " " + q.Title)
	if err := o.api(ctx, "itunes", o.ITunes+"/search?media=music&entity=album&limit=10&term="+url.QueryEscape(term), &res); err != nil {
		return nil, err
	}
	var out []Candidate
	for _, a := range res.Results {
		if sameTitle(a.Name, q.Title) && len(out) < perSource {
			out = append(out, Candidate{Source: "itunes", Ref: "itunes:" + strconv.FormatInt(a.ID, 10), Title: a.Artist + " - " + a.Name,
				URL: strings.Replace(a.Artwork, "100x100bb", "600x600bb", 1)})
		}
	}
	return out, nil
}

func (o *Online) discogsList(ctx context.Context, q Query) ([]Candidate, error) {
	params := url.Values{"type": {"release"}, "per_page": {"10"}}
	switch {
	case q.Catno != "":
		params.Set("catno", q.Catno)
	case q.Title != "":
		params.Set("release_title", q.Title)
	}
	if q.Artist != "" {
		params.Set("artist", q.Artist)
	}
	var res struct {
		Results []struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
			Year  string `json:"year"`
			Cover string `json:"cover_image"`
		} `json:"results"`
	}
	if err := o.api(ctx, "discogs", o.Discogs+"/database/search?"+params.Encode(), &res, "Authorization", "Discogs token="+o.discogsToken()); err != nil {
		return nil, err
	}
	var out []Candidate
	add := func() {
		for _, r := range res.Results {
			ref := "discogs:" + strconv.FormatInt(r.ID, 10)
			if r.Cover == "" || strings.HasSuffix(r.Cover, "spacer.gif") || len(out) >= perSource ||
				slices.ContainsFunc(out, func(c Candidate) bool { return c.Ref == ref }) {
				continue
			}
			out = append(out, Candidate{Source: "discogs", Ref: ref, Title: strings.TrimSpace(r.Title + " " + r.Year), URL: r.Cover})
		}
	}
	add()
	// few hits from the exact fields: a free text search adds the ones written another way
	if len(out) < perSource && q.Artist != "" && q.Title != "" {
		free := url.Values{"type": {"release"}, "per_page": {"10"}, "q": {q.Artist + " " + q.Title}}
		res.Results = nil
		if o.api(ctx, "discogs", o.Discogs+"/database/search?"+free.Encode(), &res, "Authorization", "Discogs token="+o.discogsToken()) == nil {
			add()
		}
	}
	return out, nil
}
