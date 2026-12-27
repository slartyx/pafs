package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/normalize"
)

// Audiobooks: an audiobook is a release dir of an audiobook library (libraries.kind), one long
// file or many chapter files. Every user has a listening position per audiobook
// (audiobook_progress): the current track and the position in it. The web player reports it while
// it plays, Subsonic apps through bookmarks, the play queue and scrobbles (subsonic_books.go), so
// a book goes on where it stopped on any device.
//
// Clients only ever send a track and a position in it. The release, the time of the tracks before
// (elapsed_ms) and whether the book is finished are worked out here.

const (
	// bookEndWindow: a position this close to the end of the last track finishes the book.
	bookEndWindow = 10_000 // ms
	// bookKeepWindow: a finished book stays finished when a late report (pause, closing the tab)
	// of the same last track arrives from this close to the end.
	bookKeepWindow = 30_000 // ms
	// A scrobble has no position, and apps send it after 4 minutes or half the track. On the last
	// track it finishes the book only when that track is short, or the stored position says the
	// track is nearly through.
	bookScrobbleShort   = 5 * 60_000 // ms
	bookScrobblePercent = 85
)

// progressMode says what a report knows.
type progressMode int

const (
	progressExact     progressMode = iota // track and position (web player, play queue, bookmark)
	progressStarted                       // the track started, no position (scrobble, submission=false)
	progressScrobbled                     // the track counts as played, no position (scrobble)
	progressRewind                        // back to the start of the track (deleteBookmark)
)

// BookProgress is a user's position in an audiobook.
type BookProgress struct {
	FolderID   int64     `json:"folderId"`
	TrackID    *int64    `json:"trackId"` // nil: the track left the index, elapsedMs still says where
	PositionMs int64     `json:"positionMs"`
	ElapsedMs  int64     `json:"elapsedMs"`
	Finished   bool      `json:"finished"`
	UpdatedAt  time.Time `json:"updatedAt"`
	TrackIndex int       `json:"trackIndex,omitempty"` // 1-based number of the track in the book (continue list, reports)
}

// Book is an audiobook with the user's position in it.
type Book struct {
	Folder
	Progress BookProgress `json:"progress"`
}

// bookTrack locates a track in its audiobook: the release, the track's length, the time and the
// number of the tracks before it in album order (own files, then the disc dirs) and whether it is
// the last one.
// No row when the track is not in a release of an audiobook library.
const bookTrack = `
WITH cur AS (
	SELECT t.id, coalesce(t.duration_ms, 0)::bigint AS dur, f.path, t.root_idx, t.file_sort,
		CASE WHEN f.is_disc THEN f.parent_id ELSE f.id END AS rel
	FROM tracks t JOIN folders f ON f.id = t.folder_id WHERE t.id = $1
)
SELECT cur.rel, cur.dur, b.ms, b.n,
	NOT EXISTS (SELECT 1 FROM tracks t JOIN folders f ON f.id = t.folder_id
		WHERE (f.id = cur.rel OR (f.parent_id = cur.rel AND f.is_disc))
			AND (f.path, t.root_idx, t.file_sort, t.id) > (cur.path, cur.root_idx, cur.file_sort, cur.id))
FROM cur JOIN folders r ON r.id = cur.rel JOIN libraries lb ON lb.id = r.library_id,
	LATERAL (SELECT coalesce(sum(coalesce(t.duration_ms, 0)), 0)::bigint AS ms, count(*)::int AS n
		FROM tracks t JOIN folders f ON f.id = t.folder_id
		WHERE (f.id = cur.rel OR (f.parent_id = cur.rel AND f.is_disc))
			AND (f.path, t.root_idx, t.file_sort, t.id) < (cur.path, cur.root_idx, cur.file_sort, cur.id)) b
WHERE r.is_release AND lb.kind = 'audiobook'`

const progressCols = `ap.folder_id, ap.track_id, ap.position_ms, ap.elapsed_ms, ap.is_finished, ap.updated_at`

func scanProgress(row pgx.Row, p *BookProgress, more ...any) error {
	return row.Scan(append([]any{&p.FolderID, &p.TrackID, &p.PositionMs, &p.ElapsedMs, &p.Finished, &p.UpdatedAt}, more...)...)
}

// nextProgress works out the new position from a report. old is the stored one (nil: none), dur
// the length of the track (0: not known), before the time of the tracks before it, last whether it
// is the last track of the book. ok=false: the report changes nothing.
func nextProgress(old *BookProgress, trackID, posMs, dur, before int64, last, ended bool, mode progressMode) (pos int64, finished, ok bool) {
	same := old != nil && old.TrackID != nil && *old.TrackID == trackID
	switch mode {
	case progressExact:
		pos = max(posMs, 0)
		if dur > 0 && (pos > dur || ended) {
			pos = dur
		}
		within := func(window int64) bool { return dur > 0 && dur-pos <= window }
		finished = last && (ended || within(bookEndWindow))
		if !finished && same && old.Finished && last && within(bookKeepWindow) {
			finished = true // a late pause or tab close right after the end
		}
	case progressStarted:
		if same { // nothing new: only "listened just now"
			pos, finished = old.PositionMs, old.Finished
		}
	case progressScrobbled:
		switch {
		case same:
			pos, finished = old.PositionMs, old.Finished
		case old != nil && old.TrackID != nil && before <= old.ElapsedMs-old.PositionMs:
			return 0, false, false // an earlier chapter, reported late: the position does not go back
		}
		if last && dur > 0 && (dur <= bookScrobbleShort || pos*100 >= dur*bookScrobblePercent) {
			finished = true
		}
	case progressRewind:
		if !same {
			return 0, false, false
		}
		finished = old.Finished
	}
	return pos, finished, true
}

// saveProgress stores a report of trackID for the user. It returns nil without an error when the
// track is not part of an audiobook, or the report changes nothing.
func (s *Server) saveProgress(ctx context.Context, userID, trackID, posMs int64, ended bool, mode progressMode, by string) (*BookProgress, error) {
	var rel, dur, before int64
	var tracksBefore int
	var last bool
	err := s.pool.QueryRow(ctx, bookTrack, trackID).Scan(&rel, &dur, &before, &tracksBefore, &last)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var old *BookProgress
	var cur BookProgress
	err = scanProgress(s.pool.QueryRow(ctx, `SELECT `+progressCols+` FROM audiobook_progress ap WHERE ap.user_id = $1 AND ap.folder_id = $2`, userID, rel), &cur)
	switch {
	case err == nil:
		old = &cur
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}
	pos, finished, ok := nextProgress(old, trackID, posMs, dur, before, last, ended, mode)
	if !ok {
		return nil, nil
	}
	var p BookProgress
	err = scanProgress(s.pool.QueryRow(ctx, `
		INSERT INTO audiobook_progress AS ap (user_id, folder_id, track_id, position_ms, elapsed_ms, is_finished, updated_at, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, now(), $7)
		ON CONFLICT (user_id, folder_id) DO UPDATE SET track_id = EXCLUDED.track_id, position_ms = EXCLUDED.position_ms,
			elapsed_ms = EXCLUDED.elapsed_ms, is_finished = EXCLUDED.is_finished, updated_at = now(), updated_by = EXCLUDED.updated_by
		RETURNING `+progressCols, userID, rel, trackID, pos, before+pos, finished, truncRunes(by, 80)), &p)
	if err != nil {
		return nil, err
	}
	p.TrackIndex = tracksBefore + 1
	return &p, nil
}

// postProgress is the heartbeat of the web player ({trackId, positionMs, ended?}): every 15 s
// while an audiobook plays, and on pause, seek, track change and when the tab closes. The answer
// is the stored position, or null when the track is no audiobook.
func (s *Server) postProgress(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TrackID    int64 `json:"trackId"`
		PositionMs int64 `json:"positionMs"`
		Ended      bool  `json:"ended"`
	}
	if err := readJSON(r, &req); err != nil || req.TrackID <= 0 || req.PositionMs < 0 {
		fail(w, 400, "expected {trackId, positionMs, ended?}")
		return
	}
	p, err := s.saveProgress(r.Context(), currentUser(r).ID, req.TrackID, req.PositionMs, req.Ended, progressExact, "web")
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

// allProgress: every position of the user (a few hundred rows at most), newest first. The web UI
// keeps them to show the state of a book in any list.
func (s *Server) allProgress(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `SELECT `+progressCols+` FROM audiobook_progress ap
		WHERE ap.user_id = $1 ORDER BY ap.updated_at DESC LIMIT 20000`, currentUser(r).ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (BookProgress, error) {
		var p BookProgress
		return p, scanProgress(row, &p)
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	if items == nil {
		items = []BookProgress{}
	}
	writeJSON(w, 200, items)
}

// folderProgress: the position in one audiobook (null: none), read right before a resume so a
// position another device just stored is used.
func (s *Server) folderProgress(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	var p BookProgress
	err := scanProgress(s.pool.QueryRow(r.Context(), `SELECT `+progressCols+` FROM audiobook_progress ap
		WHERE ap.user_id = $1 AND ap.folder_id = $2`, currentUser(r).ID, id), &p)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 200, nil)
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

// markFinished ({finished: true}) marks an audiobook as finished; the position in it is kept.
func (s *Server) markFinished(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	var req struct {
		Finished bool `json:"finished"`
	}
	if !ok || readJSON(r, &req) != nil || !req.Finished {
		fail(w, 400, "expected {finished: true} (reset: DELETE)")
		return
	}
	var p BookProgress
	err := scanProgress(s.pool.QueryRow(r.Context(), `
		INSERT INTO audiobook_progress AS ap (user_id, folder_id, is_finished, updated_by)
		SELECT $1, f.id, true, 'web' FROM folders f WHERE f.id = $2 AND f.is_release AND `+audiobookOnly+`
		ON CONFLICT (user_id, folder_id) DO UPDATE SET is_finished = true, updated_at = now(), updated_by = 'web'
		RETURNING `+progressCols, currentUser(r).ID, id), &p)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "audiobook not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

// resetProgress forgets the position in an audiobook: it is unplayed again.
func (s *Server) resetProgress(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		fail(w, 400, "bad id")
		return
	}
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM audiobook_progress WHERE user_id = $1 AND folder_id = $2`, currentUser(r).ID, id); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// bookInProgress: started and not finished (on the progress row ap).
const bookInProgress = `NOT ap.is_finished AND ap.elapsed_ms > 0`

// continueListening: the audiobooks the user is in the middle of, last listened first, each with
// the number of its current track.
func (s *Server) continueListening(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.pool.Query(ctx, `SELECT `+progressCols+`,
			coalesce((SELECT count(*) FROM tracks ct JOIN folders cf ON cf.id = ct.folder_id, tracks t JOIN folders tf ON tf.id = t.folder_id
				WHERE ct.id = ap.track_id AND (tf.id = ap.folder_id OR (tf.parent_id = ap.folder_id AND tf.is_disc))
					AND (tf.path, t.root_idx, t.file_sort, t.id) <= (cf.path, ct.root_idx, ct.file_sort, ct.id)), 0)::int
		FROM audiobook_progress ap JOIN folders f ON f.id = ap.folder_id
		WHERE ap.user_id = $1 AND `+bookInProgress+` AND f.is_release AND `+audiobookOnly+`
		ORDER BY ap.updated_at DESC LIMIT $2`, currentUser(r).ID, limit(r, 50, 200))
	if err != nil {
		serverError(w, r, err)
		return
	}
	progress, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (BookProgress, error) {
		var p BookProgress
		return p, scanProgress(row, &p, &p.TrackIndex)
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	books := []Book{}
	if len(progress) > 0 {
		ids := make([]int64, len(progress))
		for i, p := range progress {
			ids[i] = p.FolderID
		}
		fs, err := s.queryFolders(ctx, `WHERE f.id = ANY($1)`, ids)
		if err != nil {
			serverError(w, r, err)
			return
		}
		byID := map[int64]Folder{}
		for _, f := range fs {
			byID[f.ID] = f
		}
		idx, err := s.loadBookSeries(ctx, currentUser(r).ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		for _, p := range progress {
			if f, ok := byID[p.FolderID]; ok {
				idx.enrich(&f)
				books = append(books, Book{Folder: f, Progress: p})
			}
		}
	}
	writeJSON(w, 200, books)
}

// seriesMinBooks: a series or author appears in the quick-select bar once it has more than 3
// releases (at least 4 audiobooks). Smaller groups belong to "single / other" ("_single").
const (
	seriesMinBooks = 4
	epNoneSort     = 1_000_000
)

// BookSeries is one series or author with > 3 audiobooks and the user's finished count in it.
type BookSeries struct {
	Key        string  `json:"key"`
	Name       string  `json:"name"`
	Count      int     `json:"count"`
	Finished   int     `json:"finished"`
	MaxEpisode int     `json:"maxEpisode,omitempty"`
	CoverID    int64   `json:"coverId,omitempty"`
	Cover      string  `json:"cover"`
	CoverIDs   []int64 `json:"coverIds,omitempty"`
}

// BookSeriesList is the response of GET /api/audiobooks/series.
type BookSeriesList struct {
	Total          int          `json:"total"`
	Finished       int          `json:"finished"`
	SingleCount    int          `json:"singleCount"`
	SingleFinished int          `json:"singleFinished"`
	Items          []BookSeries `json:"items"`
}

var (
	umlautReplacer = strings.NewReplacer(
		"ä", "ae", "Ä", "ae",
		"ö", "oe", "Ö", "oe",
		"ü", "ue", "Ü", "ue",
		"ß", "ss",
		"???", "fragezeichen",
		"!!!", "ausrufezeichen",
		"&", " und ",
	)
	spaceRe       = regexp.MustCompile(`\s+`)
	liestRe       = regexp.MustCompile(`(?i)^.+?\s+(?:liest|lesen)\s+(.+)$`)
	seoTailRe     = regexp.MustCompile(`(?i)(?:(?:\s+(?:thriller|krimi|fantasy))?,\s*(?:thriller|krimi|fantasy|science[\s\-]*fiction|roman|h(?:ö|oe)rb(?:ü|ue)cher|h(?:ö|oe)rbuch|bestseller|und|&|[\s,])+|\s+h(?:ö|oe)rbuch)$`)
	leadZeroNumRe = regexp.MustCompile(`^0+\d+\s+(.+)$`)
	trailEpRe     = regexp.MustCompile(`(?i)[\s_\-.]+(?:f0*\d{1,4}[a-z]?|folge[\s_.\-]*\d+|teil[\s_.\-]*\d+|kapitel[\s_.\-]*\d+|band[\s_.\-]*\d+|vol\.?[\s_.\-]*\d+|box[\s_.\-]*\d+|krimi[\s_.\-]+box[\s_.\-]*\d+|se[\s_.\-]*\d+|silber[\s_.\-]*edition.*|h(?:ö|oe)rbuch[\s_.\-]*f?\d+|sonderedition[\s_.\-]*\d+)$`)

	epExplicitRe = regexp.MustCompile(`(?i)(?:^|[\s_.\-(])(?:(?:folge|teil|kapitel|band|episode|akt)[\s_.\-]*0*(\d{1,4})|f[\s_.]*0*(\d{1,4}))(?:[a-z])?(?:$|[\s_.\-)])`)
	epEdRe       = regexp.MustCompile(`(?i)(?:^|[\s_.\-(])(?:silber[\s_.\-]*edition|se|sonderedition|collectors[\s_.\-]*edition|box)[\s_.\-]*0*(\d{1,4})(?:$|[\s_.\-)])`)
	epParenRe    = regexp.MustCompile(`\([A-Za-zÄÖÜäöüß0-9_.\-\s]+?[\s_]+0*(\d{1,3})\)`)
	epSepNumRe   = regexp.MustCompile(`(?:_-_|\-\-)[\s_]*0*(\d{1,3})(?:[\s_]*(?:_-_|\-)|[\s_]+[A-Za-zÄÖÜäöüß])`)
	epDashNumRe  = regexp.MustCompile(`^[A-Za-zÄÖÜäöüß0-9_.\-]+?-(?:0(\d{1,3})|(\d{1,3}))[_\-]([A-Za-zÄÖÜäöüß].*)$`)
	epNotUnitRe  = regexp.MustCompile(`(?i)^(uhr|jahre|jahren|tage|tagen|meilen|nacht|nächte|naechte|freunde|geschwister|zwerge|m(?:ä|ae)rchen|zu|cd|cds|mp3|mp3cd|lp|tape|bit|khz|kbps)\b`)
)

func seriesKey(s string) string {
	s = umlautReplacer.Replace(s)
	f := normalize.Fold(s)
	words := strings.Fields(f)
	for i, w := range words {
		if w == "and" {
			words[i] = "und"
		}
	}
	f = strings.Join(words, " ")
	f = strings.TrimPrefix(f, "the ")
	if f == "die fuenf freunde" {
		f = "fuenf freunde"
	}
	var b strings.Builder
	for _, r := range f {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func cleanSeriesCandidate(s string) string {
	s = strings.TrimSpace(spaceRe.ReplaceAllString(strings.ReplaceAll(s, "_", " "), " "))
	if s == "" {
		return ""
	}
	if m := liestRe.FindStringSubmatch(s); m != nil {
		s = strings.TrimSpace(m[1])
	}
	if i := strings.LastIndex(s, "/"); i > 0 && i+1 < len(s) {
		if right := strings.TrimSpace(s[i+1:]); len(right) >= 3 {
			s = right
		}
	}
	if i := strings.Index(s, ":"); i > 0 && i+1 < len(s) {
		s = strings.TrimSpace(s[i+1:])
	}
	if m := leadZeroNumRe.FindStringSubmatch(s); m != nil {
		s = strings.TrimSpace(m[1])
	}
	for range 2 {
		s2 := strings.TrimSpace(trailEpRe.ReplaceAllString(s, ""))
		if s2 == "" || s2 == s {
			break
		}
		s = s2
	}
	if s2 := strings.TrimSpace(seoTailRe.ReplaceAllString(s, "")); len(s2) >= 3 {
		s = s2
	}
	if parts := strings.Split(s, ","); len(parts) == 2 {
		last, first := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		lw, fw := strings.Fields(last), strings.Fields(first)
		if len(lw) == 1 && len(fw) >= 1 && len(fw) <= 2 &&
			!strings.EqualFold(last, "gestatten") &&
			!strings.ContainsAny(s, ":-/0123456789") {
			s = first + " " + last
		}
	}
	return strings.TrimSpace(s)
}

func bookDirPrefix(name string) string {
	ln := strings.ToLower(name)
	if strings.HasPrefix(ln, "die.drei.fragezeichen") {
		return "Die drei Fragezeichen"
	}
	for _, sep := range []string{"_-_", "--"} {
		if i := strings.Index(name, sep); i > 0 {
			return name[:i]
		}
	}
	if i := strings.Index(name, "-"); i > 0 {
		return name[:i]
	}
	return name
}

// bookSeries derives the canonical series or author display name and grouping key from an
// audiobook release's dir name and tags. Sub-series (e.g. "Die drei ??? Kids" vs "Die drei ???",
// "TKKG Junior" vs "TKKG", "John Sinclair Classics" vs "John Sinclair") stay separate.
func bookSeries(name, relArtist, relTitle string) (display, key string) {
	rawDir := bookDirPrefix(name)
	dirC := cleanSeriesCandidate(rawDir)
	tagC := cleanSeriesCandidate(relArtist)

	combined := strings.ToLower(umlautReplacer.Replace(strings.ReplaceAll(name, "_", " ") + " | " + relArtist + " | " + relTitle))

	switch {
	case strings.Contains(combined, "drei fragezeichen") || strings.Contains(combined, "drei ???") ||
		strings.Contains(combined, "drei.fragezeichen") || strings.Contains(combined, "drei kids") ||
		strings.HasPrefix(combined, "ddf "):
		switch {
		case strings.Contains(combined, "kids"):
			return "Die drei ??? Kids", "diedreifragezeichenkids"
		case strings.Contains(combined, "kurzgeschichten"):
			return "Die drei ??? Kurzgeschichten", "diedreifragezeichenkurzgeschichten"
		default:
			return "Die drei ???", "diedreifragezeichen"
		}
	case strings.Contains(combined, "drei ausrufezeichen") || strings.Contains(combined, "drei !!!"):
		return "Die drei !!!", "diedreiausrufezeichen"
	case strings.Contains(combined, "tkkg"):
		if strings.Contains(combined, "junior") {
			return "TKKG Junior", "tkkgjunior"
		}
		return "TKKG", "tkkg"
	case strings.Contains(combined, "fuenf freunde") || strings.HasPrefix(combined, "dff-f"):
		switch {
		case strings.Contains(combined, "junior"):
			return "Fünf Freunde Junior", "fuenffreundejunior"
		case strings.Contains(combined, "endlich erwachsen"):
			return "Fünf Freunde Endlich Erwachsen", "fuenffreundeendlicherwachsen"
		default:
			return "Fünf Freunde", "fuenffreunde"
		}
	case strings.Contains(combined, "perry rhodan") && !strings.HasPrefix(strings.ToLower(dirC), "va") && !strings.HasPrefix(strings.ToLower(dirC), "markus heitz"):
		return "Perry Rhodan", "perryrhodan"
	case strings.Contains(combined, "john sinclair") || strings.Contains(combined, "sinclair underworld") || strings.Contains(combined, "sinclair dead zone"):
		switch {
		case strings.Contains(combined, "classics"):
			return "John Sinclair Classics", "johnsinclairclassics"
		case strings.Contains(combined, "underworld"):
			return "Sinclair Underworld", "sinclairunderworld"
		case strings.Contains(combined, "dead zone"):
			return "Sinclair Dead Zone", "sinclairdeadzone"
		case strings.Contains(combined, "suko-akten") || strings.Contains(combined, "suko akten"):
			return "John Sinclair Die Suko-Akten", "johnsinclairdiesukoakten"
		default:
			return "John Sinclair", "johnsinclair"
		}
	case strings.Contains(combined, "sherlock holmes"):
		switch {
		case strings.Contains(combined, "legends"):
			return "Sherlock Holmes Legends", "sherlockholmeslegends"
		case strings.Contains(combined, "chronicles"):
			return "Sherlock Holmes Chronicles", "sherlockholmeschronicles"
		case strings.Contains(combined, "holmes und co") || strings.Contains(combined, "holmes and co"):
			return "Sherlock Holmes & Co", "sherlockholmesundco"
		case strings.Contains(combined, "aus den archiven von sherlock holmes"):
			return "Aus den Archiven von Sherlock Holmes", "ausdenarchivenvonsherlockholmes"
		case strings.Contains(combined, "sonderermittler der krone"):
			return "Sherlock Holmes Sonderermittler der Krone", "sherlockholmessonderermittlerderkrone"
		case strings.Contains(combined, "geheimen faelle des meisterdetektivs"):
			return "Sherlock Holmes Die geheimen Fälle des Meisterdetektivs", "sherlockholmesdiegeheimenfaelledesmeisterdetektivs"
		case strings.Contains(combined, "der junge sherlock holmes"):
			return "Der Junge Sherlock Holmes", "derjungesherlockholmes"
		case !strings.HasPrefix(strings.ToLower(dirC), "va"):
			return "Sherlock Holmes", "sherlockholmes"
		}
	}

	dk, tk := seriesKey(dirC), seriesKey(tagC)
	if dk == "" && tk == "" {
		return "Unknown", "unknown"
	}
	if dk == "" {
		return tagC, tk
	}
	if tk == "" {
		return dirC, dk
	}
	// "Dieter_Nuhr-Die_Rettung_der_Welt_-_…": the dir prefix runs to the "_-_" and takes the title
	// along; the artist tag ends at the dash
	if strings.HasPrefix(strings.ToLower(dirC), strings.ToLower(tagC)+"-") {
		return tagC, tk
	}
	if dk == tk {
		if strings.ContainsAny(tagC, "äöüÄÖÜß") && !strings.Contains(tagC, "_") {
			return tagC, dk
		}
		return dirC, dk
	}
	if strings.HasPrefix(tk, dk) && len(tk) > len(dk) {
		return tagC, tk
	}
	if strings.HasSuffix(tk, dk) {
		return dirC, dk
	}
	if dk == "va" || dk == "variousartists" {
		return tagC, tk
	}
	return dirC, dk
}

// episodeNum extracts the episode/part number (> 0) from an audiobook release's dir name or title
// tag, or 0 for standalone novels without an episode number.
func episodeNum(name, relTitle string) int {
	for _, src := range []string{name, relTitle} {
		if m := epExplicitRe.FindStringSubmatch(src); m != nil {
			s := m[1]
			if s == "" {
				s = m[2]
			}
			if n, err := strconv.Atoi(s); err == nil && n > 0 && n < 10000 {
				return n
			}
		}
	}
	for _, src := range []string{name, relTitle} {
		if m := epEdRe.FindStringSubmatch(src); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n < 10000 {
				return n
			}
		}
	}
	if m := epParenRe.FindStringSubmatch(name); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n < 1000 {
			return n
		}
	}
	if m := epSepNumRe.FindStringSubmatch(name); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n < 1000 {
			return n
		}
	}
	if !strings.Contains(name, "_-_") && !strings.Contains(name, "--") {
		if m := epDashNumRe.FindStringSubmatch(name); m != nil {
			numStr := m[1]
			if numStr == "" {
				numStr = m[2]
			}
			rest := strings.ReplaceAll(m[3], "_", " ")
			if !epNotUnitRe.MatchString(rest) {
				if n, err := strconv.Atoi(numStr); err == nil && n > 0 && n < 1000 {
					return n
				}
			}
		}
	}
	return 0
}

func isGenericSeriesKey(k string) bool {
	switch k {
	case "", "unknown", "va", "variousartists", "hoerspiel", "hoerbuch", "hoerbuecher", "audiobook":
		return true
	}
	return false
}

type bookFolderMeta struct {
	series    string
	seriesKey string
	episode   int
}

type seriesCoverCand struct {
	id      int64
	state   string
	addedAt time.Time
	mtime   time.Time
	year    int
	ep      int
}

type bookSeriesGroup struct {
	key      string
	name     string
	names    map[string]int
	count    int
	finished int
	maxEp    int
	ids      []int64
	epSorts  []int64
	cands    []seriesCoverCand
}

type bookSeriesIndex struct {
	list      BookSeriesList
	byKey     map[string]*bookSeriesGroup
	singleIDs []int64
	byFolder  map[int64]bookFolderMeta
}

func (idx *bookSeriesIndex) enrich(f *Folder) {
	if idx == nil {
		return
	}
	if m, ok := idx.byFolder[f.ID]; ok {
		f.Series = m.series
		f.SeriesKey = m.seriesKey
		f.Episode = m.episode
		if m.episode > 0 {
			f.epSort = int64(m.episode)
		} else {
			f.epSort = epNoneSort
		}
	}
}

func (s *Server) loadBookSeries(ctx context.Context, userID int64) (*bookSeriesIndex, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT f.id, f.name, coalesce(f.rel_artist, ''), coalesce(f.rel_title, ''), coalesce(ap.is_finished, false),
			CASE WHEN f.cover IS NULL OR f.cover = '' THEN 'try' WHEN f.cover = 'none' THEN 'none' ELSE 'known' END,
			f.added_at, f.dir_mtime, coalesce(f.rel_year, 0)::int
		FROM folders f
		LEFT JOIN audiobook_progress ap ON ap.folder_id = f.id AND ap.user_id = $1
		WHERE f.is_release AND `+audiobookOnly, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type rawBook struct {
		id       int64
		key      string
		disp     string
		ep       int
		finished bool
	}
	var books []rawBook
	groups := map[string]*bookSeriesGroup{}

	for rows.Next() {
		var id int64
		var name, artist, title, coverState string
		var finished bool
		var addedAt, mtime time.Time
		var year int
		if err := rows.Scan(&id, &name, &artist, &title, &finished, &coverState, &addedAt, &mtime, &year); err != nil {
			return nil, err
		}
		disp, key := bookSeries(name, artist, title)
		ep := episodeNum(name, title)
		books = append(books, rawBook{id: id, key: key, disp: disp, ep: ep, finished: finished})

		g := groups[key]
		if g == nil {
			g = &bookSeriesGroup{key: key, names: map[string]int{}}
			groups[key] = g
		}
		g.names[disp]++
		g.count++
		if finished {
			g.finished++
		}
		g.ids = append(g.ids, id)
		epSort := int64(epNoneSort)
		if ep > 0 {
			epSort = int64(ep)
			if ep > g.maxEp {
				g.maxEp = ep
			}
		}
		g.epSorts = append(g.epSorts, epSort)
		if coverState != "none" {
			g.cands = append(g.cands, seriesCoverCand{
				id:      id,
				state:   coverState,
				addedAt: addedAt,
				mtime:   mtime,
				year:    year,
				ep:      ep,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	idx := &bookSeriesIndex{
		list:     BookSeriesList{Items: []BookSeries{}},
		byKey:    map[string]*bookSeriesGroup{},
		byFolder: make(map[int64]bookFolderMeta, len(books)),
	}

	for _, g := range groups {
		best := ""
		bestC := -1
		for nm, c := range g.names {
			if c > bestC || (c == bestC && (strings.ContainsAny(nm, "äöüÄÖÜß?") && !strings.ContainsAny(best, "äöüÄÖÜß?") || nm < best)) {
				best, bestC = nm, c
			}
		}
		g.name = strings.ToLower(best)
		idx.list.Total += g.count
		idx.list.Finished += g.finished
		if !isGenericSeriesKey(g.key) {
			idx.byKey[g.key] = g
		}
		if g.count >= seriesMinBooks && !isGenericSeriesKey(g.key) {
			sort.Slice(g.cands, func(i, j int) bool {
				a, b := g.cands[i], g.cands[j]
				if !a.addedAt.Equal(b.addedAt) {
					return a.addedAt.After(b.addedAt)
				}
				if !a.mtime.Equal(b.mtime) {
					return a.mtime.After(b.mtime)
				}
				if a.year != b.year {
					return a.year > b.year
				}
				if a.ep != b.ep {
					return a.ep > b.ep
				}
				return a.id > b.id
			})
			coverState := "none"
			var coverID int64
			var coverIDs []int64
			if len(g.cands) > 0 {
				coverID = g.cands[0].id
				coverState = g.cands[0].state
				if coverState == "try" {
					n := min(len(g.cands), 4)
					coverIDs = make([]int64, n)
					for i := 0; i < n; i++ {
						coverIDs[i] = g.cands[i].id
					}
				}
			}
			idx.list.Items = append(idx.list.Items, BookSeries{
				Key:        g.key,
				Name:       g.name,
				Count:      g.count,
				Finished:   g.finished,
				MaxEpisode: g.maxEp,
				CoverID:    coverID,
				Cover:      coverState,
				CoverIDs:   coverIDs,
			})
		} else {
			idx.list.SingleCount += g.count
			idx.list.SingleFinished += g.finished
			idx.singleIDs = append(idx.singleIDs, g.ids...)
		}
	}

	sort.Slice(idx.list.Items, func(i, j int) bool {
		a, b := idx.list.Items[i], idx.list.Items[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Name < b.Name
	})

	for _, b := range books {
		seriesName := ""
		seriesKey := ""
		if g := groups[b.key]; g != nil && !isGenericSeriesKey(b.key) {
			seriesName = g.name
			seriesKey = b.key
		}
		idx.byFolder[b.id] = bookFolderMeta{
			series:    seriesName,
			seriesKey: seriesKey,
			episode:   b.ep,
		}
	}
	return idx, nil
}

// audiobookOrders: the catalog also sorts by length and by year (both: the biggest first).
var audiobookOrders = map[string]folderOrder{
	"name":  folderOrders["name"],
	"added": folderOrders["added"],
	"duration": {"f.rel_duration_ms DESC, f.id DESC", func(c cursor, arg func(any) string) string {
		return fmt.Sprintf("(f.rel_duration_ms, f.id) < (%s, %s)", arg(c.D), arg(c.I))
	}, func(f Folder) cursor { return cursor{D: f.DurationMs, I: f.ID} }},
	"year": {"coalesce(f.rel_year, 0) DESC, f.sort_name, f.id", func(c cursor, arg func(any) string) string {
		y := arg(c.D)
		return fmt.Sprintf("(coalesce(f.rel_year, 0) < %s OR (coalesce(f.rel_year, 0) = %s AND (f.sort_name, f.id) > (%s, %s)))",
			y, y, arg(c.K), arg(c.I))
	}, func(f Folder) cursor {
		c := cursor{K: f.sortName, I: f.ID}
		if f.Year != nil {
			c.D = int64(*f.Year)
		}
		return c
	}},
}

// seriesEpisodeOrder sorts a selected series by episode number ascending (1, 2, ... 10 ... 100),
// with non-numbered releases after the numbered episodes in natural name order.
var seriesEpisodeOrder = folderOrder{
	order: "sr.ep_sort, f.sort_name, f.id",
	after: func(c cursor, arg func(any) string) string {
		return fmt.Sprintf("(sr.ep_sort, f.sort_name, f.id) > (%s, %s, %s)", arg(c.D), arg(c.K), arg(c.I))
	},
	key: func(f Folder) cursor {
		return cursor{D: f.epSort, K: f.sortName, I: f.ID}
	},
}

// bookFilter is the shared WHERE of the catalog and its letter index: ?series=, ?status=, ?q=.
type bookFilter struct {
	join, where  string
	args         []any
	episodeOrder bool // a series is selected: it sorts by episode number
	none         bool // an unknown series: nothing matches
}

func (f *bookFilter) arg(v any) string {
	f.args = append(f.args, v)
	return fmt.Sprintf("$%d", len(f.args))
}

// newBookFilter reads the filter parameters; errMsg != "" is a bad request.
func newBookFilter(r *http.Request, userID int64, idx *bookSeriesIndex) (f *bookFilter, errMsg string) {
	q := r.URL.Query()
	f = &bookFilter{
		args:  []any{userID},
		join:  `LEFT JOIN audiobook_progress ap ON ap.folder_id = f.id AND ap.user_id = $1 `,
		where: `f.is_release AND ` + audiobookOnly,
	}
	seriesParam := strings.TrimSpace(q.Get("series"))
	switch {
	case seriesParam == "" || seriesParam == "all":
	case seriesParam == "_single":
		ids := idx.singleIDs
		if ids == nil {
			ids = []int64{}
		}
		f.where += ` AND f.id = ANY(` + f.arg(ids) + `::bigint[])`
	default:
		g := idx.byKey[seriesParam]
		if g == nil {
			f.none = true
			return f, ""
		}
		f.join += `JOIN unnest(` + f.arg(g.ids) + `::bigint[], ` + f.arg(g.epSorts) + `::bigint[]) AS sr(id, ep_sort) ON sr.id = f.id `
		f.episodeOrder = true
	}
	switch q.Get("status") {
	case "", "all":
	case "progress":
		f.where += ` AND ` + bookInProgress
	case "finished":
		f.where += ` AND ap.is_finished`
	case "unplayed":
		f.where += ` AND (ap.folder_id IS NULL OR (NOT ap.is_finished AND ap.elapsed_ms = 0))`
	default:
		return nil, "status must be all, progress, unplayed or finished"
	}
	if genreParam := strings.TrimSpace(q.Get("genre")); genreParam != "" && genreParam != "all" {
		f.where += ` AND lower(f.genre) = lower(` + f.arg(genreParam) + `)`
	}
	if cond, a := contains("(f.search_text || ' ' || lower(coalesce(f.genre, '')) || ' ' || translate(lower(coalesce(f.genre, '')), '-', ' '))", q.Get("q"), len(f.args)+1); cond != "" {
		f.where += ` AND ` + cond
		f.args = append(f.args, a...)
	}
	return f, ""
}

// audiobooks is the catalog: the releases of the audiobook libraries, filtered by ?series= (a
// series key, or "_single" for standalone audiobooks with <= 3 books), ?status= (all, progress,
// unplayed, finished) and ?q= (words of the dir name), sorted by ?sort= (name, added, duration,
// year).
func (s *Server) audiobooks(w http.ResponseWriter, r *http.Request) {
	c, has, err := readCursor(r)
	if err != nil {
		fail(w, 400, "bad cursor")
		return
	}
	ctx := r.Context()
	userID := currentUser(r).ID
	idx, err := s.loadBookSeries(ctx, userID)
	if err != nil {
		serverError(w, r, err)
		return
	}

	q := r.URL.Query()
	f, msg := newBookFilter(r, userID, idx)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	if f.none {
		writeJSON(w, 200, Page[Folder]{Items: []Folder{}, Total: new(int64)})
		return
	}
	join, where, arg, useEpisodeOrder := f.join, f.where, f.arg, f.episodeOrder
	sortBy := listSort(r, "name", "added", "duration", "year")
	o := audiobookOrders[sortBy]
	if useEpisodeOrder && sortBy == "name" {
		o = seriesEpisodeOrder
	}
	if sortBy == "name" {
		jumpEpStr := strings.TrimSpace(q.Get("jumpEp"))
		jump := strings.ToLower(strings.TrimSpace(q.Get("jump")))
		if useEpisodeOrder && jumpEpStr != "" {
			if ep, err := strconv.Atoi(jumpEpStr); err == nil && ep > 1 {
				where += ` AND sr.ep_sort >= ` + arg(int64(ep))
			}
		} else if jump != "" && jump != "#" {
			ch := string([]rune(jump)[0])
			if ch >= "a" && ch <= "z" {
				where += ` AND f.sort_name >= ` + arg(ch)
				o = audiobookOrders["name"]
			}
		}
	}
	n := limit(r, 200, 1000)
	countArgs := f.args[:len(f.args):len(f.args)]
	sql := join + `WHERE ` + where
	if has {
		sql += ` AND ` + o.after(c, arg)
	}
	sql += ` ORDER BY ` + o.order + ` LIMIT ` + arg(n+1)
	items, err := s.queryFolders(ctx, sql, f.args...)
	if err != nil {
		serverError(w, r, err)
		return
	}
	for i := range items {
		idx.enrich(&items[i])
	}
	p := page(items, n, o.key)
	if !has {
		var total int64
		if s.pool.QueryRow(ctx, `SELECT count(*) FROM folders f `+join+`WHERE `+where, countArgs...).Scan(&total) == nil {
			p.Total = &total
		}
	}
	writeJSON(w, 200, p)
}

// BookIndex is the letter index of the filtered catalog: how many audiobooks start with each
// letter (by sort name; "#" = digits and anything else), for the jump navigation.
type BookIndex struct {
	Total      int64   `json:"total"`
	Letters    []Count `json:"letters"`
	MaxEpisode int     `json:"maxEpisode"`
}

// audiobookIndex: ?series= ?status= ?q= like the catalog.
func (s *Server) audiobookIndex(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := currentUser(r).ID
	idx, err := s.loadBookSeries(ctx, userID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	f, msg := newBookFilter(r, userID, idx)
	if msg != "" {
		fail(w, 400, msg)
		return
	}
	out := BookIndex{Letters: []Count{}}
	if f.none {
		writeJSON(w, 200, out)
		return
	}
	if f.episodeOrder {
		if g := idx.byKey[strings.TrimSpace(r.URL.Query().Get("series"))]; g != nil {
			out.MaxEpisode = g.maxEp
		}
	}
	rows, err := s.pool.Query(ctx, `SELECT left(f.sort_name, 1), count(*) FROM folders f `+f.join+`WHERE `+f.where+` GROUP BY 1`, f.args...)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var ch string
		var n int64
		if err := rows.Scan(&ch, &n); err != nil {
			serverError(w, r, err)
			return
		}
		if len(ch) != 1 || ch[0] < 'a' || ch[0] > 'z' {
			ch = "#"
		}
		counts[ch] += n
		out.Total += n
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	for _, ch := range strings.Split("#abcdefghijklmnopqrstuvwxyz", "") {
		if n := counts[ch]; n > 0 {
			out.Letters = append(out.Letters, Count{Name: ch, Count: int(n)})
		}
	}
	writeJSON(w, 200, out)
}

// audiobookSeries: the detected audiobook series and authors (> 3 books), ordered by total count
// descending, with the user's finished count per series.
func (s *Server) audiobookSeries(w http.ResponseWriter, r *http.Request) {
	idx, err := s.loadBookSeries(r.Context(), currentUser(r).ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, idx.list)
}

// audiobookGenres: the genres of the audiobooks with their number of books (worked out by the
// server, see metadata.go; placeholders left out).
func (s *Server) audiobookGenres(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	rows, err := s.pool.Query(ctx, `
		SELECT f.genre, count(*)::int
		FROM folders f
		WHERE f.is_release AND `+audiobookOnly+` AND f.genre IS NOT NULL AND f.genre <> ''
		GROUP BY f.genre
		ORDER BY 2 DESC, 1 ASC`)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	byName := map[string]int{}
	for rows.Next() {
		var name string
		var count int
		if err := rows.Scan(&name, &count); err != nil {
			serverError(w, r, err)
			return
		}
		if isBogusAudiobookGenre(name) {
			continue
		}
		if norm := classifyAudiobookGenre(name); norm != "" {
			name = norm
		}
		byName[name] += count
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	out := make([]Count, 0, len(byName))
	for name, count := range byName {
		out = append(out, Count{Name: name, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	writeJSON(w, 200, out)
}

// libraryKind: "music" or "audiobook" ("" when there is no such library).
func (s *Server) libraryKind(ctx context.Context, id int) string {
	var kind string
	s.pool.QueryRow(ctx, `SELECT kind FROM libraries WHERE id = $1`, id).Scan(&kind)
	return strings.TrimSpace(kind)
}
