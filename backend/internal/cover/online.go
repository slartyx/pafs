package cover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"plainaudiofs/internal/normalize"
)

// Online looks a cover up on the web, asking the sources in the configured order until one has it:
//
//   - musicbrainz: search by catalog number, then by artist and title; the front image from the Cover
//     Art Archive, of the release or else of its release group (another edition of the same album)
//   - deezer, itunes: album search by artist and title, no key needed
//   - discogs: search by catalog number, then by artist and title; only with a personal token
//
// The release view's facts about artist and album (Info) also ask MusicBrainz, then Wikidata and
// the English Wikipedia, and Last.fm when a key is set.
//
// Only these APIs and their image hosts are ever contacted (image URLs from an answer are checked
// against that list, redirects too), each API at most at the rate its rules ask for. Nothing but the
// artist, title and catalog number of the release leaves the server.
type Online struct {
	Sources      []string // musicbrainz, deezer, itunes, discogs: asked in this order
	MB, CAA      string   // base URLs, without a trailing slash
	Deezer       string
	ITunes       string
	Discogs      string
	DiscogsToken string // empty: discogs is skipped
	Wikidata     string // facts: Wikidata and the English Wikipedia (summaries)
	Wikipedia    string
	Commons      string // label logos: Wikimedia Commons files named by Wikidata
	LastFM       string
	LastFMKey    string // empty: Last.fm is not asked
	UserAgent    string
	Client       *http.Client

	mu   sync.Mutex
	last map[string]time.Time // per API: time of the last request
}

// Query is what is known about a release. Artist and Catno may be empty.
type Query struct {
	Artist, Title, Catno string
}

const (
	maxCandidate = 3  // releases tried per search
	minScore     = 85 // MusicBrainz match score (0..100)
	maxImage     = 10 << 20
)

// gaps between two requests to one API, from their published limits (with some room)
var gaps = map[string]time.Duration{
	"musicbrainz": mbGap,                   // 1 per second
	"deezer":      250 * time.Millisecond,  // 50 per 5 seconds
	"itunes":      3500 * time.Millisecond, // about 20 per minute
	"discogs":     1100 * time.Millisecond, // 60 per minute with a token
	"wikidata":    250 * time.Millisecond,
	"wikipedia":   250 * time.Millisecond,
	"lastfm":      250 * time.Millisecond, // 5 per second
}

const mbGap = 1100 * time.Millisecond

// busyPause: the wait before an API that answered "busy" is asked again; it doubles with every
// further busy answer (2, 4, 8, 16 s) and holds all requests to that API, not only the one that was
// told. busyTries: how often one request is tried in all. MusicBrainz throttles under load and then
// answers half of the requests with 503 even at our 1 per second.
var busyPause = 2 * time.Second

const busyTries = 5

// image hosts the APIs link to (https only), besides the configured base URLs
var imageHosts = []string{"archive.org", "dzcdn.net", "deezer.com", "mzstatic.com", "discogs.com", "wikimedia.org"}

// ErrOnline is a failed lookup (network, rate limit, server error): worth another try later. Not
// finding a cover is no error.
var ErrOnline = errors.New("online cover lookup failed")

// NewOnline makes a search over the given sources with the default API addresses; tests and other
// mirrors change the fields before the first Find.
func NewOnline(sources []string, userAgent string) *Online {
	o := &Online{
		Sources: sources, UserAgent: userAgent,
		MB: "https://musicbrainz.org", CAA: "https://coverartarchive.org", Deezer: "https://api.deezer.com",
		ITunes: "https://itunes.apple.com", Discogs: "https://api.discogs.com",
		Wikidata: "https://www.wikidata.org", Wikipedia: "https://en.wikipedia.org", Commons: "https://commons.wikimedia.org", LastFM: "https://ws.audioscrobbler.com",
	}
	o.Client = &http.Client{
		Timeout: 25 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 4 {
				return errors.New("too many redirects")
			}
			if !o.allowed(req.URL) {
				return fmt.Errorf("redirect to %s refused", req.URL.Hostname())
			}
			return nil
		},
	}
	return o
}

func hostOf(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// allowed: a host of a configured API, or an https image host of one of them.
func (o *Online) allowed(u *url.URL) bool {
	h := u.Hostname()
	for _, b := range []string{o.MB, o.CAA, o.Deezer, o.ITunes, o.Discogs, o.Wikidata, o.Wikipedia, o.Commons, o.LastFM} {
		if h != "" && h == hostOf(b) {
			return true
		}
	}
	if u.Scheme != "https" {
		return false
	}
	for _, d := range imageHosts {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// Configure changes the sources and keys while the server runs (the admin's server settings).
func (o *Online) Configure(sources []string, discogsToken, lastFMKey string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.Sources, o.DiscogsToken, o.LastFMKey = sources, discogsToken, lastFMKey
}

func (o *Online) discogsToken() string {
	_, t, _ := o.keys()
	return t
}

// keys: the sources and keys of now.
func (o *Online) keys() (sources []string, discogsToken, lastFMKey string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.Sources, o.DiscogsToken, o.LastFMKey
}

// wait keeps the request rate of one API; false when ctx ended first.
func (o *Online) wait(ctx context.Context, api string) bool {
	o.mu.Lock()
	if o.last == nil {
		o.last = map[string]time.Time{}
	}
	next := o.last[api].Add(gaps[api])
	if now := time.Now(); next.Before(now) {
		next = now
	}
	o.last[api] = next
	o.mu.Unlock()
	t := time.NewTimer(time.Until(next))
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (o *Online) get(ctx context.Context, u string, limit int64, header ...string) ([]byte, string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("User-Agent", o.UserAgent)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := o.Client.Do(req)
	if err != nil {
		return nil, "", 0, fmt.Errorf("%w: %v", ErrOnline, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, "", resp.StatusCode, fmt.Errorf("%w: %v", ErrOnline, err)
	}
	return b, resp.Header.Get("Content-Type"), resp.StatusCode, nil
}

// hold puts the next request to an API off by d at least (it answered "busy").
func (o *Online) hold(api string, d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.last == nil {
		o.last = map[string]time.Time{}
	}
	if t := time.Now().Add(d - gaps[api]); t.After(o.last[api]) {
		o.last[api] = t // wait adds the gap again
	}
}

// api asks one API (keeping its rate) and decodes the JSON answer into v. An API that is busy (503,
// 429) is asked again after growing pauses (busyPause), busyTries times in all.
func (o *Online) api(ctx context.Context, name, u string, v any, header ...string) error {
	var body []byte
	var status int
	pause := busyPause
	for try := 1; ; try++ {
		if !o.wait(ctx, name) {
			return ctx.Err()
		}
		var err error
		body, _, status, err = o.get(ctx, u, 1<<20, header...)
		if err != nil {
			return err
		}
		if try == busyTries || (status != http.StatusServiceUnavailable && status != http.StatusTooManyRequests) {
			break
		}
		o.hold(name, pause)
		pause *= 2
	}
	if status != http.StatusOK {
		return fmt.Errorf("%w: %s answered %d", ErrOnline, name, status)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrOnline, name, err)
	}
	return nil
}

// image downloads a cover found in an answer. nil data, nil error: there is none (404, no image).
func (o *Online) image(ctx context.Context, raw string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || raw == "" || !o.allowed(u) {
		return nil, nil // an image host we do not know: not fetched
	}
	img, ctype, status, err := o.get(ctx, raw, maxImage)
	switch {
	case err != nil:
		return nil, err
	case status == http.StatusOK && strings.HasPrefix(ctype, "image/") && len(img) > 0:
		return img, nil
	case status >= 500 || status == http.StatusTooManyRequests:
		return nil, fmt.Errorf("%w: %s answered %d", ErrOnline, u.Hostname(), status)
	}
	return nil, nil
}

// Find returns the raw front cover image and where it came from: a MusicBrainz release id,
// "rg:<release group id>", "deezer:<id>", "itunes:<id>" or "discogs:<id>". nil data with a nil
// error: no source has it. ErrOnline when nothing was found but a source could not be asked (worth
// another try later).
func (o *Online) Find(ctx context.Context, q Query) (data []byte, ref string, err error) {
	q = Query{Artist: queryText(q.Artist), Title: queryText(q.Title), Catno: queryText(q.Catno)}
	if q.Title == "" && q.Catno == "" {
		return nil, "", nil
	}
	var failed error
	sources, discogsToken, _ := o.keys()
	for _, src := range sources {
		var find func(context.Context, Query) ([]byte, string, error)
		switch src {
		case "musicbrainz":
			find = o.musicBrainz
		case "deezer":
			find = o.deezer
		case "itunes":
			find = o.iTunes
		case "discogs":
			if discogsToken == "" {
				continue
			}
			find = o.discogs
		default:
			continue
		}
		data, ref, err := find(ctx, q)
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if err != nil {
			failed = err // the next source may still have it
			continue
		}
		if data != nil {
			return data, ref, nil
		}
	}
	return nil, "", failed
}

func (o *Online) musicBrainz(ctx context.Context, q Query) ([]byte, string, error) {
	type release struct {
		ID           string `json:"id"`
		Score        int    `json:"score"`
		Title        string `json:"title"`
		ReleaseGroup struct {
			ID string `json:"id"`
		} `json:"release-group"`
		LabelInfo []struct {
			Catno string `json:"catalog-number"`
		} `json:"label-info"`
	}
	search := func(query string) ([]release, error) {
		var res struct {
			Releases []release `json:"releases"`
		}
		err := o.api(ctx, "musicbrainz", o.MB+"/ws/2/release/?fmt=json&limit=8&query="+url.QueryEscape(query), &res)
		return res.Releases, err
	}
	var groups []string
	tryReleases := func(rs []release, match func(release) bool) ([]byte, string, error) {
		tried := 0
		for _, r := range rs {
			if r.Score < minScore || !match(r) {
				continue
			}
			if tried++; tried > maxCandidate {
				break
			}
			img, err := o.image(ctx, o.CAA+"/release/"+url.PathEscape(r.ID)+"/front-500")
			if err != nil || img != nil {
				return img, r.ID, err
			}
			// this release has no cover: another edition in its release group may
			if g := r.ReleaseGroup.ID; g != "" && !slices.Contains(groups, g) {
				groups = append(groups, g)
			}
		}
		return nil, "", nil
	}

	artist := ""
	if q.Artist != "" {
		artist = ` AND artist:"` + q.Artist + `"`
	}
	if q.Catno != "" { // catalog number and artist name one release, whatever the dir calls its title
		rs, err := search(`catno:"` + q.Catno + `"` + artist)
		if err != nil {
			return nil, "", err
		}
		img, id, err := tryReleases(rs, func(r release) bool {
			for _, l := range r.LabelInfo {
				if fold(l.Catno) == fold(q.Catno) {
					return catnoFits(r.Title, q)
				}
			}
			return false
		})
		if err != nil || img != nil {
			return img, id, err
		}
	}
	if q.Title != "" {
		rs, err := search(`release:"` + q.Title + `"` + artist)
		if err != nil {
			return nil, "", err
		}
		img, id, err := tryReleases(rs, func(r release) bool { return sameTitle(r.Title, q.Title) })
		if err != nil || img != nil {
			return img, id, err
		}
	}
	for i, g := range groups {
		if i == 2 {
			break
		}
		img, err := o.image(ctx, o.CAA+"/release-group/"+url.PathEscape(g)+"/front-500")
		if err != nil || img != nil {
			return img, "rg:" + g, err
		}
	}
	return nil, "", nil
}

func (o *Online) deezer(ctx context.Context, q Query) ([]byte, string, error) {
	if q.Title == "" {
		return nil, "", nil
	}
	term := `album:"` + q.Title + `"`
	if q.Artist != "" {
		term = `artist:"` + q.Artist + `" ` + term
	}
	type album struct {
		ID      int64  `json:"id"`
		Title   string `json:"title"`
		CoverXL string `json:"cover_xl"`
		Cover   string `json:"cover_big"`
		Artist  struct {
			Name string `json:"name"`
		} `json:"artist"`
	}
	var res struct {
		Data  []album `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := o.api(ctx, "deezer", o.Deezer+"/search/album?limit=10&q="+url.QueryEscape(term), &res); err != nil {
		return nil, "", err
	}
	if res.Error != nil { // Deezer answers 200 with an error object (quota and the like)
		return nil, "", fmt.Errorf("%w: deezer: %s", ErrOnline, res.Error.Message)
	}
	exactFirst(res.Data, func(a album) string { return a.Title }, q.Title)
	tried := 0
	for _, a := range res.Data {
		if !sameTitle(a.Title, q.Title) || !sameArtist(a.Artist.Name, q.Artist) {
			continue
		}
		if tried++; tried > maxCandidate {
			break
		}
		img, err := o.image(ctx, firstOf(a.CoverXL, a.Cover))
		if err != nil || img != nil {
			return img, "deezer:" + strconv.FormatInt(a.ID, 10), err
		}
	}
	return nil, "", nil
}

func (o *Online) iTunes(ctx context.Context, q Query) ([]byte, string, error) {
	if q.Title == "" {
		return nil, "", nil
	}
	term := strings.TrimSpace(q.Artist + " " + q.Title)
	type album struct {
		ID      int64  `json:"collectionId"`
		Name    string `json:"collectionName"`
		Artist  string `json:"artistName"`
		Artwork string `json:"artworkUrl100"`
	}
	var res struct {
		Results []album `json:"results"`
	}
	if err := o.api(ctx, "itunes", o.ITunes+"/search?media=music&entity=album&limit=10&term="+url.QueryEscape(term), &res); err != nil {
		return nil, "", err
	}
	exactFirst(res.Results, func(a album) string { return a.Name }, q.Title)
	tried := 0
	for _, a := range res.Results {
		if !sameTitle(a.Name, q.Title) || !sameArtist(a.Artist, q.Artist) {
			continue
		}
		if tried++; tried > maxCandidate {
			break
		}
		// the artwork URL names its size: ask for 600 px instead of 100
		img, err := o.image(ctx, strings.Replace(a.Artwork, "100x100bb", "600x600bb", 1))
		if err != nil || img != nil {
			return img, "itunes:" + strconv.FormatInt(a.ID, 10), err
		}
	}
	return nil, "", nil
}

// AudiobookGenre asks the iTunes Search API (base: the iTunes URL, read from the config on every
// call) for each term in order and returns the genre of the first audiobook whose author or title
// holds the words of the term, "" when none does. Shares the iTunes request rate with the covers.
func (o *Online) AudiobookGenre(ctx context.Context, base string, terms ...string) (string, error) {
	if o == nil || base == "" {
		return "", nil
	}
	type item struct {
		ArtistName       string `json:"artistName"`
		CollectionName   string `json:"collectionName"`
		PrimaryGenreName string `json:"primaryGenreName"`
	}
	seen := make(map[string]bool, len(terms))
	for _, raw := range terms {
		term := strings.TrimSpace(raw)
		if term == "" || seen[strings.ToLower(term)] {
			continue
		}
		seen[strings.ToLower(term)] = true
		var res struct {
			Results []item `json:"results"`
		}
		u := strings.TrimRight(base, "/") + "/search?term=" + url.QueryEscape(term) + "&media=audiobook&country=de&limit=5"
		if err := o.api(ctx, "itunes", u, &res); err != nil {
			return "", err
		}
		for _, r := range res.Results {
			if !termMatchesResult(term, r.ArtistName+" "+r.CollectionName) {
				continue
			}
			if g := strings.TrimSpace(r.PrimaryGenreName); g != "" {
				return g, nil
			}
		}
	}
	return "", nil
}

// termMatchesResult: a found audiobook belongs to the term when its words (3+ letters) are words of
// the found author and title – whole words, so "ALF" does not find "Alfred Adler". A word of 5+
// letters may also start a longer word ("Fitzek" in "Fitzeks"). One word must match, two of
// several, or at least half of them.
func termMatchesResult(term, candidate string) bool {
	cand := map[string]bool{}
	var long []string
	for _, w := range strings.FieldsFunc(normalize.Fold(candidate), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		cand[w] = true
		long = append(long, w)
	}
	if len(cand) == 0 {
		return false
	}
	matched, significant := 0, 0
	for _, w := range strings.FieldsFunc(normalize.Fold(term), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) < 3 {
			continue
		}
		significant++
		hit := cand[w]
		if !hit && len([]rune(w)) >= 5 {
			for _, c := range long {
				if strings.HasPrefix(c, w) {
					hit = true
					break
				}
			}
		}
		if hit {
			matched++
		}
	}
	switch {
	case significant == 0:
		return false
	case significant == 1:
		return matched == 1
	default:
		return matched >= 1 && (matched*2 >= significant || matched >= 2)
	}
}

func (o *Online) discogs(ctx context.Context, q Query) ([]byte, string, error) {
	type result struct {
		ID    int64  `json:"id"`
		Title string `json:"title"` // "Artist - Title"
		Catno string `json:"catno"`
		Cover string `json:"cover_image"`
	}
	search := func(params url.Values) ([]result, error) {
		params.Set("type", "release")
		params.Set("per_page", "10")
		var res struct {
			Results []result `json:"results"`
		}
		err := o.api(ctx, "discogs", o.Discogs+"/database/search?"+params.Encode(), &res, "Authorization", "Discogs token="+o.discogsToken())
		return res.Results, err
	}
	title := func(r result) string { // the part after "Artist - "
		if _, t, ok := strings.Cut(r.Title, " - "); ok {
			return t
		}
		return r.Title
	}
	try := func(rs []result, match func(result) bool) ([]byte, string, error) {
		tried := 0
		for _, r := range rs {
			if strings.HasSuffix(r.Cover, "spacer.gif") || !match(r) { // spacer.gif: no image
				continue
			}
			if tried++; tried > maxCandidate {
				break
			}
			img, err := o.image(ctx, r.Cover)
			if err != nil || img != nil {
				return img, "discogs:" + strconv.FormatInt(r.ID, 10), err
			}
		}
		return nil, "", nil
	}
	if q.Catno != "" {
		params := url.Values{"catno": {q.Catno}}
		if q.Artist != "" {
			params.Set("artist", q.Artist)
		}
		rs, err := search(params)
		if err != nil {
			return nil, "", err
		}
		img, ref, err := try(rs, func(r result) bool { return fold(r.Catno) == fold(q.Catno) && catnoFits(title(r), q) })
		if err != nil || img != nil {
			return img, ref, err
		}
	}
	if q.Title == "" {
		return nil, "", nil
	}
	params := url.Values{"release_title": {q.Title}}
	if q.Artist != "" {
		params.Set("artist", q.Artist)
	}
	rs, err := search(params)
	if err != nil {
		return nil, "", err
	}
	img, ref, err := try(rs, func(r result) bool { return sameTitle(title(r), q.Title) })
	if err != nil || img != nil || q.Artist == "" {
		return img, ref, err
	}
	// the exact fields miss names written another way: a free text search, the hit still has to
	// fit by artist and title
	rs, err = search(url.Values{"q": {q.Artist + " " + q.Title}})
	if err != nil {
		return nil, "", err
	}
	return try(rs, func(r result) bool {
		return sameTitle(title(r), q.Title) && sameArtist(discogsArtist(r.Title), q.Artist)
	})
}

// discogsArtist: the artist of a Discogs search hit ("Artist - Title"; "Artist (2)" for
// namesakes).
func discogsArtist(hit string) string {
	a, _, _ := strings.Cut(hit, " - ")
	if i := strings.LastIndex(a, " ("); i > 0 && strings.HasSuffix(a, ")") {
		a = a[:i]
	}
	return a
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// exactFirst moves the hits named exactly like the asked title in front of the looser ones
// ("Homogenic" before "Homogenic (Live)"), keeping the order of the API otherwise.
func exactFirst[T any](list []T, title func(T) string, asked string) {
	want := fold(asked)
	rank := func(v T) int {
		if fold(title(v)) == want {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(list, func(a, b T) int { return rank(a) - rank(b) })
}

// catnoFits:a release found by its catalog number is the asked one when the artist was part of the
// search too (catalog numbers repeat across labels), else its title has to fit.
func catnoFits(found string, q Query) bool {
	return q.Artist != "" || q.Title == "" || sameTitle(found, q.Title)
}

// queryText makes a name safe inside a quoted Lucene phrase: scene underscores become spaces, quotes
// and backslashes go.
func queryText(s string) string {
	s = strings.NewReplacer("_", " ", `"`, " ", `\`, " ").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// fold: lower case without accents ("Homogénic" = "Homogenic"), letters and digits only.
func fold(s string) string {
	var b strings.Builder
	for _, r := range normalize.Fold(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// sameTitle: the found release is the asked one (or one name holds the other: "Title (Remastered)").
func sameTitle(found, asked string) bool {
	a, b := fold(found), fold(asked)
	if a == "" || b == "" {
		return false
	}
	return a == b || (len(b) >= 4 && strings.Contains(a, b)) || (len(a) >= 4 && strings.Contains(b, a))
}

// sameArtist: like sameTitle; no asked artist (compilations) fits anything. The keyword searches of
// Deezer and iTunes return loose matches, so the artist is checked too.
func sameArtist(found, asked string) bool {
	if fold(asked) == "" {
		return true
	}
	return sameTitle(found, asked)
}
