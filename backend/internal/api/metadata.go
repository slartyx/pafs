package api

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/cover"
)

// The genre of an audiobook. ID3 tags of audiobooks rarely hold one ("Speech", "Hörbuch", a music
// genre by mistake), so the server works it out and stores it in folders.genre (a scan keeps it,
// see scanner/finalize.go). The sources, strongest first:
//
//  0. the genre an admin set for the series by hand (audiobook_series_genres, seriesGenre)
//  1. a few known series (knownSeriesGenre)
//  2. the genre tags of the tracks and the genre of a [ZS] dir (genre_hint)
//  3. the series or author name ("Captain Future" -> Sci-Fi)
//  4. the majority of the other books of the series, for books whose only cue is a word in their
//     own title ("Das geheime Wissen der Ahnen" alone says nothing about the series)
//  5. that word in the title
//  6. what iTunes said (genre_online, asked once per series or book while online covers are on)
//
// The genre stored before is never a source: a wrong guess would confirm itself on every run.
// Words that also occur in ordinary titles ("Wissen", "Gesellschaft", "Erinnerungen") only count
// in genre fields (tags, iTunes), not in names.

var bogusGenreRe = regexp.MustCompile(`^(speech|unknown|hrspiel|hrbuch|hörbüch|hoerbuech)\b|\s0000$`)

// isBogusAudiobookGenre reports whether g is no audiobook genre: an ID3 placeholder ("Speech",
// "Hörbuch", "Hörspiel", "Unknown 0000", a broken "Hrspiel"), a "<genre> 0000" year stub or a music
// genre tagged by mistake.
func isBogusAudiobookGenre(g string) bool {
	s := strings.ToLower(strings.TrimSpace(g))
	if s == "" || bogusGenreRe.MatchString(s) {
		return true
	}
	switch s {
	case "sprache", "vocal", "spoken", "spoken word", "spoken & audio", "podcast", "podcasts",
		"hörbuch", "hoerbuch", "hörbücher", "hoerbuecher", "hörbücher auf deutsch",
		"hörbücher, hörbücher auf deutsch", "audiobook", "audiobooks", "audio-guide", "audio guide",
		"bühnenstück", "buehnenstueck", "hörspiel", "hoerspiel", "hörspiele", "hoerspiele",
		"other", "sonstiges", "none", "diverses", "misc", "genre",
		"pop", "pop-folk", "dance", "electronic", "blues", "swing", "chanson", "classical",
		"instrumental", "soundtrack", "cabaret", "space", "filme/videospiele",
		"acoustic", "meditative", "opera", "polsk punk", "punk", "rock", "metal", "jazz",
		"ambient", "folk", "country", "hip-hop", "hip hop", "rap", "reggae", "soul", "r&b",
		"techno", "house", "trance", "trip-hop", "speek":
		return true
	}
	return false
}

// knownSeriesGenre: series whose genre no name or title gives away (by series key, see seriesKey).
// Kept short on purpose: the name lists below and the series majority cover most series.
var knownSeriesGenre = map[string]string{
	"alf":              "Kinder & Jugend",
	"5geschwister":     "Kinder & Jugend",
	"fuenfgeschwister": "Kinder & Jugend",
	"unicornacademy":   "Kinder & Jugend",
	"dieschluempfe":    "Kinder & Jugend",
	"schluempfe":       "Kinder & Jugend",
	"pointwhitmark":    "Kinder & Jugend",
	"loewenzahn":       "Kinder & Jugend",
	"gabrielburns":     "Horror",
	"diepsiakten":      "Horror",
	"psiakten":         "Horror",
}

// classifyAudiobookGenre maps genre fields (ID3 genre tags, the iTunes genre; several may be joined
// with "|") to one of the canonical genres ("Horror", "Sci-Fi", "Fantasy", "Thriller", "Krimi",
// "Kinder & Jugend", "Abenteuer", "Historisch", "Comedy & Humor", "Biografie", "Sachbuch &
// Ratgeber", "Erotik", "Roman"), "" when none fits. Broad parent categories ("Krimis & Thriller")
// only count when no specific one does.
func classifyAudiobookGenre(texts ...string) string {
	parts := genreParts(texts)
	for _, low := range parts {
		if isBogusAudiobookGenre(low) || broadGenre(low) != "" {
			continue
		}
		if g := matchGenre(low, true); g != "" {
			return g
		}
	}
	for _, low := range parts {
		if g := broadGenre(low); g != "" {
			return g
		}
	}
	return ""
}

// classifyBookName maps names and titles (series, author, book title, dir name) to a canonical
// genre with the specific cues only: a word like "Wissen" in a title says nothing.
func classifyBookName(texts ...string) string {
	for _, low := range genreParts(texts) {
		if g := matchGenre(low, false); g != "" {
			return g
		}
	}
	return ""
}

func genreParts(texts []string) []string {
	var parts []string
	for _, t := range texts {
		for _, p := range strings.Split(t, "|") {
			if s := strings.TrimSpace(strings.ReplaceAll(p, "_", " ")); s != "" {
				parts = append(parts, strings.ToLower(s))
			}
		}
	}
	return parts
}

func broadGenre(low string) string {
	switch low {
	case "krimis & thriller", "krimi und thriller", "krimis und thriller", "mysteries & thrillers":
		return "Krimi"
	case "science fiction & fantasy", "science-fiction & fantasy", "science-fiction und fantasy", "sci-fi und fantasy", "sci-fi & fantasy":
		return "Sci-Fi"
	case "literatur & belletristik", "belletristik":
		return "Roman"
	}
	return ""
}

// hasWordStart: sub occurs in s at the start of a word ("kinder" in "Kinderlieder", not "roman" in
// "Neuromancer").
func hasWordStart(s, sub string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], sub)
		if j < 0 {
			return false
		}
		at := i + j
		if at == 0 {
			return true
		}
		r := []rune(s[:at])
		if prev := r[len(r)-1]; !unicode.IsLetter(prev) && !unicode.IsDigit(prev) {
			return true
		}
		i = at + len(sub)
	}
}

// genreCue is one genre with its cues; field: cues that only count in genre fields.
type genreCue struct {
	genre       string
	cues, field []string
}

// genreCues in the order they are tried: horror and kids first (a kids' crime series is kids),
// the broad ones (Sachbuch, Roman) last.
var genreCues = []genreCue{
	{"Horror", []string{
		"horror", "grusel", "geisterjäger", "geisterjaeger", "geister-schocker", "geisterschocker",
		"dämonen", "daemonen", "lovecraft", "cthulhu", "übernatürlich", "uebernatuerlich", "paranormal",
		"creepy", "ghostly tales", "midnight tales", "schwarze serie", "dark holmes", "dr. morbius",
		"morbius", "zamorra", "dorian hunter", "larry brent", "john sinclair", "tony ballard",
		"dreamland grusel", "holy horror", "gruselkabinett", "gruselserie", "van helsing",
		"frankenstein und der zirkel", "dracula und der zirkel", "gabriel burns", "psi-akten",
		"stephen king", "edgar allan poe",
	}, nil},
	{"Kinder & Jugend", []string{
		"kinder", "jugend", "kids", "junior", "märchen", "maerchen", "bibi blocksberg",
		"benjamin blümchen", "benjamin bluemchen", "bibi und tina", "sternenschweif", "sternenfohlen",
		"fünf freunde", "fuenf freunde", "drei ausrufezeichen", "drei ??? kids", "drei fragezeichen kids",
		"tkkg junior", "teufelskicker", "fussballbande", "fußballbande", "fuchsbande", "hui buh",
		"woozle goozle", "astrid lindgren", "hedda hex", "bob der baumeister", "ducktales", "conni",
		"ellis kaut", "pumuckl", "haferhorde", "lisa & fiona", "wieso weshalb warum", "was ist was",
		"fantastische fibi", "biene maja", "räuber hotzenplotz", "raeuber hotzenplotz", "petterson",
		"5 geschwister", "fünf geschwister", "fuenf geschwister", "unicorn academy", "schlümpfe",
		"schluempfe", "walt disney", "löwenzahn", "loewenzahn", "point whitmark", "hanni und nanni",
		"simsalagrimm", "sandmännchen", "sandmaennchen", "enid blyton", "otfried preußler",
		"otfried preussler", "cornelia funke", "pippi langstrumpf", "spongebob",
	}, nil},
	{"Sci-Fi", []string{
		"science-fiction", "science fiction", "sci-fi", "scifi", "space opera", "cyberpunk", "dystop",
		"zeitreise", "außerirdisch", "ausserirdisch", "perry rhodan", "sternenozean", "mark brandis",
		"heliosphere", "fraktal", "captain future", "jan tenner", "per anhalter", "warhammer 40",
		"star wars", "star trek", "rick future", "isaac asimov", "stanislaw lem", "cixin liu",
		"andreas eschbach", "brandon q. morris",
	}, nil},
	{"Fantasy", []string{
		"fantasy", "romantasy", "litrpg", "drachen", "elfen", "zwerge", "harry potter",
		"herr der ringe", "scheibenwelt", "terry pratchett", "schwarze auge", "masters of the universe",
		"erin hunter", "warrior cats", "walter moers", "zamonien", "hexer", "witcher", "eragon",
	}, nil},
	{"Thriller", []string{
		"thriller", "psychothriller", "politthriller", "wirtschaftsthriller", "verschwörung",
		"verschwoerung", "offenbarung 23", "dan brown", "sebastian fitzek", "simon beckett",
		"alex sol", "chris carter", "spionage", "arno strobel", "tess gerritsen", "karin slaughter",
	}, []string{"spannung"}},
	{"Krimi", []string{
		"krimi", "kriminal", "detektiv", "cosy crime", "kommissar", "tatort",
		"sherlock holmes", "moriarty", "van dusen", "irene adler", "oscar wilde und mycroft holmes",
		"arthur conan doyle", "denkmaschine", "henning mankell", "drei fragezeichen", "drei ???",
		"tkkg", "gestatten, piefke", "pater brown", "miss marple", "hercule poirot",
		"agatha christie", "edgar wallace", "donna leon", "charlotte link", "håkan nesser",
		"hakan nesser", "minette walters", "mary higgins clark",
	}, []string{"polizei", "criminal", "ermittlungen"}},
	{"Abenteuer", []string{
		"abenteuer", "jules verne", "karl may", "winnetou", "schatzinsel", "robinson crusoe",
		"europa die originale",
	}, nil},
	{"Historisch", []string{"historisch", "mittelalter", "ken follett", "rebecca gabl"}, []string{"antike", "zeitgeschichte"}},
	{"Comedy & Humor", []string{
		"comedy", "humor", "humour", "kabarett", "satire", "komödie", "komoedie",
		"marc-uwe kling", "känguru", "kaenguru", "mirja boes", "torsten sträter", "tommy jaud",
		"dieter nuhr", "badesalz", "bodo bach", "gerhard polt",
	}, nil},
	{"Biografie", []string{"biografi", "biographi", "memoiren", "autobiografi", "autobiographi"}, []string{"erinnerungen"}},
	{"Sachbuch & Ratgeber", []string{
		"sachbuch", "sachbücher", "sachbuecher", "ratgeber", "basiswissen", "hörwissen", "hoerwissen",
		"meditation", "rhetorik", "vogelstimmen", "faelle des bnd", "fälle des bnd", "true crime",
	}, []string{
		"psychologie", "philosophie", "wirtschaft", "finanzen", "karriere", "politik", "gesellschaft",
		"naturwissenschaft", "wissen", "gesundheit", "ernährung", "bildung", "lernen", "religion",
		"spiritualität",
	}},
	{"Erotik", []string{"erotik", "erotic"}, nil},
	{"Roman", []string{"roman", "liebesroman", "erzählung", "erzaehlung", "franz kafka", "phantastische geschichten"},
		[]string{"literatur", "drama", "klassiker"}},
}

// matchGenre: the first genre with a cue at a word start in low; field adds the cues that only
// count in genre fields.
func matchGenre(low string, field bool) string {
	for _, g := range genreCues {
		for _, c := range g.cues {
			if hasWordStart(low, c) {
				return g.genre
			}
		}
		if field {
			for _, c := range g.field {
				if hasWordStart(low, c) {
					return g.genre
				}
			}
		}
	}
	return ""
}

// displayGenre: the genre to show for a stored genre ("" for a placeholder).
func displayGenre(g string) string {
	if isBogusAudiobookGenre(g) {
		return ""
	}
	if c := classifyAudiobookGenre(g); c != "" {
		return c
	}
	return strings.TrimSpace(g)
}

// ---------- working it out ----------

// bookGenreRow is one audiobook with everything its genre is worked out from.
type bookGenreRow struct {
	id                    int64
	name, artist, title   string
	stored                string // the genre stored now (kept while a lookup is pending, never a source)
	tags                  string // the genre tags of its tracks and the [ZS] genre, "|" joined
	track, album          string // a track title and an album tag
	online                string
	asked                 bool
	seriesKey, seriesName string
	genre                 string // worked out
	level                 int    // how strong: 5 set by hand, 4 known series, 3 tags, 2 series or author name, 1 title
	pending               bool   // no genre yet, iTunes not asked: keep the stored one meanwhile
}

const bookGenreRows = `
SELECT f.id, f.name, coalesce(f.rel_artist, ''), coalesce(f.rel_title, ''), coalesce(f.genre, ''),
	concat_ws('|', t.genres, f.genre_hint), coalesce(t.track, ''), coalesce(t.album, ''),
	coalesce(f.genre_online, ''), f.genre_online_at IS NOT NULL
FROM folders f JOIN libraries lb ON lb.id = f.library_id
LEFT JOIN LATERAL (
	SELECT string_agg(DISTINCT t.genre, '|') AS genres, min(t.title) AS track, min(t.album) AS album
	FROM tracks t JOIN folders c ON c.id = t.folder_id
	WHERE c.id = f.id OR (c.parent_id = f.id AND c.is_disc)) t ON true
WHERE f.is_release AND lb.kind = 'audiobook'`

// firstRealTag: the first genre tag that is no placeholder, as it is ("Mystery").
func firstRealTag(tags string) string {
	for _, t := range strings.Split(tags, "|") {
		if t = strings.TrimSpace(t); t != "" && !isBogusAudiobookGenre(t) {
			return t
		}
	}
	return ""
}

// fromOnline: the genre of an iTunes answer, else the first real tag.
func (r *bookGenreRow) fromOnline() string {
	if g := classifyAudiobookGenre(r.online); g != "" {
		return g
	}
	if g := strings.TrimSpace(r.online); g != "" && !isBogusAudiobookGenre(g) {
		return g
	}
	return firstRealTag(r.tags)
}

// decideBookGenres works out the genre of every book from its own sources and its series (rules
// 1–6 above). Books that need iTunes and were not asked yet are pending when online is on.
// manual: the genres set by hand, by series key.
func decideBookGenres(rows []*bookGenreRow, online bool, manual map[string]string) {
	for _, r := range rows {
		disp, key := bookSeries(r.name, r.artist, r.title)
		if !isGenericSeriesKey(key) {
			r.seriesKey, r.seriesName = key, disp
		}
		switch {
		case r.seriesKey != "" && manual[r.seriesKey] != "":
			r.genre, r.level = manual[r.seriesKey], 5
		case knownSeriesGenre[r.seriesKey] != "":
			r.genre, r.level = knownSeriesGenre[r.seriesKey], 4
		case classifyAudiobookGenre(r.tags) != "":
			r.genre, r.level = classifyAudiobookGenre(r.tags), 3
		case classifyBookName(r.seriesName, r.artist) != "":
			r.genre, r.level = classifyBookName(r.seriesName, r.artist), 2
		case classifyBookName(r.title, r.track, r.album, r.name) != "":
			r.genre, r.level = classifyBookName(r.title, r.track, r.album, r.name), 1
		}
	}
	// the majority of a series, weighted by how strong each book's cue is
	votes := map[string]map[string]int{}
	for _, r := range rows {
		if r.seriesKey == "" || r.genre == "" {
			continue
		}
		if votes[r.seriesKey] == nil {
			votes[r.seriesKey] = map[string]int{}
		}
		votes[r.seriesKey][r.genre] += r.level
	}
	major := map[string]string{}
	for key, v := range votes {
		best, n := "", 0
		for g, c := range v {
			if c > n || (c == n && g < best) {
				best, n = g, c
			}
		}
		major[key] = best
	}
	for _, r := range rows {
		if r.level <= 1 && major[r.seriesKey] != "" {
			r.genre = major[r.seriesKey]
		}
		if r.genre != "" {
			continue
		}
		if r.asked {
			r.genre = r.fromOnline()
		} else if online {
			r.pending = true
		} else {
			r.genre = firstRealTag(r.tags)
		}
	}
}

// audiobookGenres runs one pass at a time; a request during a pass runs another one after it.
type audiobookGenreJob struct {
	mu     sync.Mutex
	online atomic.Bool // the online part runs
	again  atomic.Bool // asked for while it ran
}

// genreOnline: the iTunes genre lookup is on (online covers with iTunes as a source).
func (s *Server) genreOnline() bool {
	return s.coversOnline() && slices.Contains(s.cfg.CoverSources, "itunes") && s.cfg.CoverITunesURL != ""
}

// refreshAudiobookGenres works out the genre of every audiobook from the index and stores what
// changed; then, in the background and only while online covers are on, it asks iTunes once for
// the series and books that are still open. Runs after every scan, at the start and after a
// library changed its kind; reads no shares. online: genreOnline() as the caller saw it (read by
// the caller, so the run at the start reads no config in the background).
func (s *Server) refreshAudiobookGenres(ctx context.Context, online bool) {
	pending := s.decideAndStoreGenres(ctx, online)
	if len(pending) == 0 || !online {
		return
	}
	if !s.genreJob.online.CompareAndSwap(false, true) {
		s.genreJob.again.Store(true)
		return
	}
	go func() {
		defer s.genreJob.online.Store(false)
		s.askOnlineGenres(scanCtx, pending)
		if s.genreJob.again.CompareAndSwap(true, false) {
			go s.refreshAudiobookGenres(scanCtx, s.genreOnline())
		}
	}()
}

// startAudiobookGenres runs refreshAudiobookGenres without waiting for it.
func (s *Server) startAudiobookGenres() {
	online := s.genreOnline()
	go s.refreshAudiobookGenres(scanCtx, online)
}

// decideAndStoreGenres is the local part; it returns the books still waiting for iTunes.
func (s *Server) decideAndStoreGenres(ctx context.Context, online bool) []*bookGenreRow {
	s.genreJob.mu.Lock()
	defer s.genreJob.mu.Unlock()
	rows, err := s.pool.Query(ctx, bookGenreRows)
	if err != nil {
		slog.Warn("audiobook genres", "err", err)
		return nil
	}
	var all []*bookGenreRow
	for rows.Next() {
		r := &bookGenreRow{}
		if err := rows.Scan(&r.id, &r.name, &r.artist, &r.title, &r.stored, &r.tags, &r.track, &r.album, &r.online, &r.asked); err != nil {
			rows.Close()
			slog.Warn("audiobook genres", "err", err)
			return nil
		}
		all = append(all, r)
	}
	rows.Close()
	manual, err := s.manualSeriesGenres(ctx)
	if err != nil {
		slog.Warn("audiobook genres", "err", err)
		return nil
	}
	decideBookGenres(all, online, manual)

	var ids []int64
	var genres []string
	var pending []*bookGenreRow
	for _, r := range all {
		if r.pending {
			pending = append(pending, r)
			continue
		}
		if r.genre != r.stored {
			ids, genres = append(ids, r.id), append(genres, r.genre)
		}
	}
	if err := s.storeBookGenres(ctx, ids, genres); err != nil {
		slog.Warn("audiobook genres", "err", err)
		return nil
	}
	if len(ids) > 0 {
		slog.Info("audiobook genres updated", "changed", len(ids), "waiting for itunes", len(pending))
	}
	return pending
}

// storeBookGenres sets folders.genre ("" = none).
func (s *Server) storeBookGenres(ctx context.Context, ids []int64, genres []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `UPDATE folders f SET genre = nullif(u.g, '')
		FROM unnest($1::bigint[], $2::text[]) AS u(id, g) WHERE f.id = u.id`, ids, genres)
	return err
}

// askOnlineGenres asks iTunes once per series (the biggest first), then per book, and stores the
// answer with the genre it gives. A failed request is asked again on the next run; after 5 in a
// row (no network, rate limit) this run stops.
func (s *Server) askOnlineGenres(ctx context.Context, pending []*bookGenreRow) {
	type group struct {
		terms []string
		rows  []*bookGenreRow
	}
	bySeries := map[string]*group{}
	var groups []*group
	for _, r := range pending {
		title := cover.CleanTitle(r.title, "", "", "")
		if r.seriesKey != "" {
			g := bySeries[r.seriesKey]
			if g == nil {
				g = &group{}
				if title != "" {
					g.terms = append(g.terms, r.seriesName+" "+title)
				}
				g.terms = append(g.terms, r.seriesName)
				if r.artist != "" && !strings.EqualFold(r.artist, r.seriesName) {
					g.terms = append(g.terms, r.artist)
				}
				bySeries[r.seriesKey] = g
				groups = append(groups, g)
			}
			g.rows = append(g.rows, r)
			continue
		}
		g := &group{rows: []*bookGenreRow{r}}
		if t := strings.TrimSpace(r.artist + " " + title); t != "" {
			g.terms = append(g.terms, t)
		}
		if r.artist != "" {
			g.terms = append(g.terms, r.artist)
		}
		groups = append(groups, g)
	}
	sort.SliceStable(groups, func(i, j int) bool { return len(groups[i].rows) > len(groups[j].rows) })

	failed, asked := 0, 0
	for _, g := range groups {
		if ctx.Err() != nil || !s.genreOnline() {
			return
		}
		ids := make([]int64, len(g.rows))
		for i, r := range g.rows {
			ids[i] = r.id
		}
		reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		raw, err := s.online.AudiobookGenre(reqCtx, s.cfg.CoverITunesURL, g.terms...)
		cancel()
		if err != nil {
			if failed++; failed >= 5 {
				slog.Warn("audiobook genre lookup stopped after 5 failures in a row", "err", err)
				return
			}
			continue
		}
		failed = 0
		asked++
		var genres []string
		for _, r := range g.rows {
			r.online = raw
			genres = append(genres, r.fromOnline())
		}
		// answer and genre in one statement: nobody sees a book as asked without its genre
		if _, err := s.pool.Exec(ctx, `UPDATE folders f SET genre_online = $3, genre_online_at = now(), genre = nullif(u.g, '')
			FROM unnest($1::bigint[], $2::text[]) AS u(id, g) WHERE f.id = u.id`, ids, genres, raw); err != nil {
			slog.Warn("audiobook genres", "err", err)
			return
		}
	}
	if asked > 0 {
		slog.Info("audiobook genres asked online", "lookups", asked)
	}
}

// ---------- set by hand ----------

// manualSeriesGenres: the genres an admin set, by series key.
func (s *Server) manualSeriesGenres(ctx context.Context) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT series_key, genre FROM audiobook_series_genres`)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var k, g string
	_, err = pgx.ForEachRow(rows, []any{&k, &g}, func() error {
		out[k] = g
		return nil
	})
	return out, err
}

// SeriesGenre is the genre of an audiobook series: the most common genre of its books, and whether
// an admin set it by hand.
type SeriesGenre struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Books  int    `json:"books"`
	Genre  string `json:"genre"`
	Manual bool   `json:"manual"`
}

// seriesGenre answers GET /api/audiobooks/series/{key}/genre.
func (s *Server) seriesGenre(w http.ResponseWriter, r *http.Request) {
	g, ok := s.loadSeriesGenre(w, r)
	if ok {
		writeJSON(w, 200, g)
	}
}

// loadSeriesGenre reads the series of the path; on failure it has answered.
func (s *Server) loadSeriesGenre(w http.ResponseWriter, r *http.Request) (SeriesGenre, bool) {
	ctx := r.Context()
	key := r.PathValue("key")
	idx, err := s.loadBookSeries(ctx, currentUser(r).ID)
	if err != nil {
		serverError(w, r, err)
		return SeriesGenre{}, false
	}
	grp := idx.byKey[key]
	if grp == nil {
		fail(w, 404, "series not found")
		return SeriesGenre{}, false
	}
	out := SeriesGenre{Key: key, Name: grp.name, Books: len(grp.ids)}
	if err := s.pool.QueryRow(ctx, `SELECT coalesce((SELECT genre FROM folders WHERE id = ANY($1) AND genre IS NOT NULL
			GROUP BY genre ORDER BY count(*) DESC, genre LIMIT 1), ''),
		EXISTS (SELECT 1 FROM audiobook_series_genres WHERE series_key = $2)`, grp.ids, key).Scan(&out.Genre, &out.Manual); err != nil {
		serverError(w, r, err)
		return SeriesGenre{}, false
	}
	return out, true
}

// setSeriesGenre: PUT {genre} sets the genre of a series by hand (admins), DELETE goes back to the
// worked out one. The books get it at once; the answer is the series as it is then.
func (s *Server) setSeriesGenre(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, ok := s.loadSeriesGenre(w, r); !ok {
		return
	}
	key := r.PathValue("key")
	if r.Method == http.MethodDelete {
		if _, err := s.pool.Exec(ctx, `DELETE FROM audiobook_series_genres WHERE series_key = $1`, key); err != nil {
			serverError(w, r, err)
			return
		}
	} else {
		var req struct {
			Genre string `json:"genre"`
		}
		if err := readJSON(r, &req); err != nil {
			fail(w, 400, "expected {genre}")
			return
		}
		g := strings.Join(strings.Fields(req.Genre), " ")
		if g == "" || utf8.RuneCountInString(g) > 40 || isBogusAudiobookGenre(g) {
			fail(w, 400, "the genre must be 1-40 characters and no placeholder like \"Speech\"")
			return
		}
		if c := classifyAudiobookGenre(g); c != "" {
			g = c // "krimi" -> "Krimi", as the worked out genres are spelled
		}
		if _, err := s.pool.Exec(ctx, `INSERT INTO audiobook_series_genres (series_key, genre, set_by) VALUES ($1, $2, $3)
			ON CONFLICT (series_key) DO UPDATE SET genre = EXCLUDED.genre, set_by = EXCLUDED.set_by, set_at = now()`,
			key, g, currentUser(r).Username); err != nil {
			serverError(w, r, err)
			return
		}
	}
	// the books follow now (index only; asks iTunes in the background only for books still open)
	s.refreshAudiobookGenres(ctx, s.genreOnline())
	if g, ok := s.loadSeriesGenre(w, r); ok {
		writeJSON(w, 200, g)
	}
}
