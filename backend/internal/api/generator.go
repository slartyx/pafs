package api

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// The generator (multi-search): filters on the releases, free text on release names and track
// titles, and a random draw of up to max single tracks (mode tracks) or max release dirs (mode
// releases). Smart playlists store the same rules and draw anew on every play.
//
// Every filter works on the release (folders.is_release): genre is the release genre, year the
// year of the release name, artist and label the release's, lang the tag in its name. So a filter
// only ever touches the ~100k releases, never the million tracks; only the free text also looks at
// track titles (trigram index), which also finds a track on a VA compilation.
//
// Without a library the draw takes music only: no audiobook chapter lands in a random playlist. A
// rule that names an audiobook library draws from it.

const (
	genMax         = 2000 // max tracks or releases per draw
	genPlayTracks  = 5000 // tracks of drawn releases loaded to play them (the queue's size)
	genTrackCap    = maxCount
	langNone       = "none" // releases without a language tag (English or no vocals)
	optionsMaxAge  = time.Minute
	genModeTracks  = "tracks"
	genModeRelease = "releases"
)

var langCodeRe = regexp.MustCompile(`^[a-z]{2}$`)

// Ref names an artist or label: the id, and the name in case the id changed (an artist without
// releases is removed and gets a new id when it comes back).
type Ref struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Rules are the generator filters; stored as playlists.rules for a smart playlist.
type Rules struct {
	V         int      `json:"v"`
	Q         string   `json:"q,omitempty"`
	Library   *int     `json:"library,omitempty"`
	Genres    []string `json:"genres,omitempty"`
	YearFrom  *int     `json:"yearFrom,omitempty"`
	YearTo    *int     `json:"yearTo,omitempty"`
	Langs     []string `json:"langs,omitempty"` // ISO 639-1 codes, "none" = no tag
	Artist    *Ref     `json:"artist,omitempty"`
	Label     *Ref     `json:"label,omitempty"`
	AddedDays int      `json:"addedDays,omitempty"`
	Max       int      `json:"max"`
	Mode      string   `json:"mode"`
}

// check fills the defaults and rejects what is out of range.
func (r *Rules) check() error {
	r.V = 1
	r.Q = strings.TrimSpace(r.Q)
	if r.Max == 0 {
		r.Max = 100
	}
	if r.Mode == "" {
		r.Mode = genModeTracks
	}
	switch {
	case utf8.RuneCountInString(r.Q) > 200:
		return errors.New("query too long")
	case r.Max < 1 || r.Max > genMax:
		return fmt.Errorf("max must be 1 to %d", genMax)
	case r.Mode != genModeTracks && r.Mode != genModeRelease:
		return errors.New("mode must be tracks or releases")
	case len(r.Genres) > 50 || len(r.Langs) > 50:
		return errors.New("too many genres or languages")
	case r.YearFrom != nil && (*r.YearFrom < 1000 || *r.YearFrom > 9999), r.YearTo != nil && (*r.YearTo < 1000 || *r.YearTo > 9999):
		return errors.New("bad year")
	case r.AddedDays < 0 || r.AddedDays > 36500:
		return errors.New("bad number of days")
	}
	for _, l := range r.Langs {
		if l != langNone && !langCodeRe.MatchString(l) {
			return fmt.Errorf("bad language %q", l)
		}
	}
	return nil
}

// releaseFilter is the WHERE clause on the release f for every filter but the text, with args
// numbered from 1.
func (r *Rules) releaseFilter() (string, []any) {
	conds := []string{"f.is_release"}
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if r.Library != nil {
		conds = append(conds, "f.library_id = "+arg(*r.Library))
	} else {
		conds = append(conds, musicOnly)
	}
	if len(r.Genres) > 0 {
		conds = append(conds, "f.genre = ANY("+arg(r.Genres)+"::text[])")
	}
	if r.YearFrom != nil {
		conds = append(conds, "f.rel_year >= "+arg(*r.YearFrom))
	}
	if r.YearTo != nil {
		conds = append(conds, "f.rel_year <= "+arg(*r.YearTo))
	}
	if len(r.Langs) > 0 {
		c := "f.lang = ANY(" + arg(r.Langs) + "::text[])"
		if slices.Contains(r.Langs, langNone) {
			c = "(" + c + " OR f.lang IS NULL)"
		}
		conds = append(conds, c)
	}
	for _, e := range []struct {
		ref   *Ref
		col   string
		table string
	}{{r.Artist, "f.artist_id", "artists"}, {r.Label, "f.label_id", "labels"}} {
		if e.ref != nil {
			conds = append(conds, fmt.Sprintf("%s IN (SELECT id FROM %s WHERE id = %s OR name = %s)", e.col, e.table, arg(e.ref.ID), arg(e.ref.Name)))
		}
	}
	if r.AddedDays > 0 {
		conds = append(conds, "f.added_at >= now() - make_interval(days => "+arg(r.AddedDays)+")")
	}
	return strings.Join(conds, " AND "), args
}

// unit is what the draw picks from: a whole release (its tracks), or one track that matched the
// text in a release whose name did not.
type unit struct {
	rel    int64
	tracks int
	track  int64 // set for a single track
}

// Draw is the result of a run: tracks (mode tracks) or release dirs (mode releases).
type Draw struct {
	Tracks          []Track  `json:"tracks"`
	Releases        []Folder `json:"releases"`
	MatchedTracks   int64    `json:"matchedTracks"`
	MatchedReleases int64    `json:"matchedReleases"`
	Capped          bool     `json:"capped"` // more track matches than counted
	Rules           Rules    `json:"rules"`
}

// draw runs the rules: the matching units, then a random pick.
func (s *Server) draw(ctx context.Context, rules Rules) (Draw, error) {
	d := Draw{Tracks: []Track{}, Releases: []Folder{}, Rules: rules}
	units, capped, err := s.matchUnits(ctx, &rules)
	if err != nil {
		return d, err
	}
	d.Capped = capped
	rels := map[int64]bool{}
	for _, u := range units {
		d.MatchedTracks += int64(u.tracks)
		rels[u.rel] = true
	}
	d.MatchedReleases = int64(len(rels))
	if len(units) == 0 {
		return d, nil
	}
	if rules.Mode == genModeRelease {
		d.Releases, err = s.pickReleases(ctx, units, rules.Max)
	} else {
		d.Tracks, err = s.pickTracks(ctx, units, rules.Max)
	}
	return d, err
}

// matchUnits: the releases that pass the filters and whose name matches the text (all of them
// without text), plus, with text, the tracks that match it in other releases that pass. In mode
// releases those tracks bring their whole release.
func (s *Server) matchUnits(ctx context.Context, r *Rules) ([]unit, bool, error) {
	filter, args := r.releaseFilter()
	m := newMatcher(r.Q)
	nameCond := "true"
	if !m.empty() {
		c, a := m.where("f.search_text", len(args)+1)
		nameCond = "f.has_audio AND " + c
		args = append(args, a...)
	}
	rows, err := s.pool.Query(ctx, `SELECT f.id, f.rel_tracks FROM folders f WHERE `+filter+` AND `+nameCond, args...)
	if err != nil {
		return nil, false, err
	}
	var units []unit
	var u unit
	_, err = pgx.ForEachRow(rows, []any{&u.rel, &u.tracks}, func() error {
		if u.tracks > 0 {
			units = append(units, u)
		}
		return nil
	})
	if err != nil || m.empty() || m.shortOnly() { // short words only: too slow on the tracks (see matcher)
		return units, false, err
	}
	// tracks matching the text in releases that pass the filters, but not by their name
	filter, args = r.releaseFilter()
	tc, ta := m.where("t.search_text", len(args)+1)
	args = append(args, ta...)
	nc, na := m.where("f.search_text", len(args)+1)
	args = append(args, na...)
	q := fmt.Sprintf(`SELECT t.id, f.id FROM tracks t JOIN folders tf ON tf.id = t.folder_id
		JOIN folders f ON f.id = CASE WHEN tf.is_disc THEN tf.parent_id ELSE tf.id END
		WHERE %s AND %s AND NOT (%s) LIMIT %d`, tc, filter, nc, genTrackCap+1)
	rows, err = s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, false, err
	}
	var t unit
	n := 0
	byRel := map[int64]int{} // mode releases: one unit per release
	_, err = pgx.ForEachRow(rows, []any{&t.track, &t.rel}, func() error {
		n++
		if n > genTrackCap {
			return nil
		}
		if r.Mode == genModeRelease {
			byRel[t.rel] = 0
			return nil
		}
		units = append(units, unit{rel: t.rel, tracks: 1, track: t.track})
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if len(byRel) > 0 {
		ids := make([]int64, 0, len(byRel))
		for id := range byRel {
			ids = append(ids, id)
		}
		rows, err := s.pool.Query(ctx, `SELECT id, rel_tracks FROM folders WHERE id = ANY($1) AND rel_tracks > 0`, ids)
		if err != nil {
			return nil, false, err
		}
		_, err = pgx.ForEachRow(rows, []any{&u.rel, &u.tracks}, func() error {
			units = append(units, unit{rel: u.rel, tracks: u.tracks})
			return nil
		})
		if err != nil {
			return nil, false, err
		}
	}
	return units, n > genTrackCap, nil
}

// pickReleases takes max random releases.
func (s *Server) pickReleases(ctx context.Context, units []unit, max int) ([]Folder, error) {
	rand.Shuffle(len(units), func(i, j int) { units[i], units[j] = units[j], units[i] })
	ids := make([]int64, 0, min(max, len(units)))
	for _, u := range units[:min(max, len(units))] {
		ids = append(ids, u.rel)
	}
	items, err := s.queryFolders(ctx, `JOIN unnest($1::bigint[]) WITH ORDINALITY AS q(id, ord) ON q.id = f.id ORDER BY q.ord`, ids)
	if items == nil {
		items = []Folder{}
	}
	return items, err
}

// releaseTracks: the tracks of the releases in their order, each in album order (its own files,
// then its disc dirs), at most genPlayTracks.
func (s *Server) releaseTracks(ctx context.Context, ids []int64) ([]Track, error) {
	items, err := s.queryTracks(ctx, `JOIN unnest($1::bigint[]) WITH ORDINALITY AS q(id, ord) ON q.id = coalesce(p.id, f.id)
		WHERE f.id = ANY($1) OR (f.is_disc AND f.parent_id = ANY($1))
		ORDER BY q.ord, f.path, t.root_idx, t.file_sort, t.id LIMIT $2`, ids, genPlayTracks)
	if items == nil {
		items = []Track{}
	}
	return items, err
}

// generatorTracks loads the tracks of drawn releases to play or save them.
func (s *Server) generatorTracks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ReleaseIDs []int64 `json:"releaseIds"`
	}
	if err := readJSON(r, &req); err != nil || len(req.ReleaseIDs) > genMax {
		fail(w, 400, fmt.Sprintf("expected {releaseIds} with at most %d ids", genMax))
		return
	}
	items, err := s.releaseTracks(r.Context(), req.ReleaseIDs)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, items)
}

// pickTracks draws max distinct random tracks: random positions over all matching tracks, each
// release weighted by its track count, so the tracks table is only read for the picked ones.
func (s *Server) pickTracks(ctx context.Context, units []unit, max int) ([]Track, error) {
	ends := make([]int, len(units)) // ends[i]: first position after unit i
	total := 0
	for i, u := range units {
		total += u.tracks
		ends[i] = total
	}
	type want struct {
		rel int64
		k   int
	}
	order := make([]any, 0, max) // int64 track id or want, in draw order
	var rels []int64
	var wRel []int64
	var wK []int32
	seenRel := map[int64]bool{}
	for _, pos := range samplePositions(total, max) {
		i := sort.SearchInts(ends, pos+1)
		u := units[i]
		if u.track != 0 {
			order = append(order, u.track)
			continue
		}
		k := pos - (ends[i] - u.tracks)
		order = append(order, want{u.rel, k})
		wRel, wK = append(wRel, u.rel), append(wK, int32(k))
		if !seenRel[u.rel] {
			seenRel[u.rel] = true
			rels = append(rels, u.rel)
		}
	}
	found := map[want]int64{}
	if len(rels) > 0 {
		// the k-th track of a release in album order (its own files, then its disc dirs)
		rows, err := s.pool.Query(ctx, `SELECT x.id, x.rel, x.k FROM (
				SELECT t.id, CASE WHEN f.is_disc THEN f.parent_id ELSE f.id END AS rel,
					(row_number() OVER (PARTITION BY CASE WHEN f.is_disc THEN f.parent_id ELSE f.id END
						ORDER BY f.path, t.root_idx, t.file_sort, t.id) - 1)::int AS k
				FROM tracks t JOIN folders f ON f.id = t.folder_id
				WHERE f.id = ANY($1) OR (f.is_disc AND f.parent_id = ANY($1))) x
			JOIN unnest($2::bigint[], $3::int[]) AS w(rel, k) ON w.rel = x.rel AND w.k = x.k`, rels, wRel, wK)
		if err != nil {
			return nil, err
		}
		var id, rel int64
		var k int
		_, err = pgx.ForEachRow(rows, []any{&id, &rel, &k}, func() error {
			found[want{rel, k}] = id
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	ids := make([]int64, 0, len(order))
	dup := map[int64]bool{}
	for _, o := range order {
		var id int64
		switch v := o.(type) {
		case int64:
			id = v
		case want:
			id = found[v] // 0: the release has fewer tracks than counted (changed since the last scan)
		}
		if id != 0 && !dup[id] {
			dup[id] = true
			ids = append(ids, id)
		}
	}
	items, err := s.queryTracks(ctx, `JOIN unnest($1::bigint[]) WITH ORDINALITY AS q(id, ord) ON q.id = t.id ORDER BY q.ord`, ids)
	if items == nil {
		items = []Track{}
	}
	return items, err
}

// samplePositions returns min(n, total) distinct random numbers in [0, total), in random order.
func samplePositions(total, n int) []int {
	if n >= total {
		return rand.Perm(total)
	}
	if total <= 4*n { // dense: a shuffled prefix
		return rand.Perm(total)[:n]
	}
	seen := make(map[int]bool, n)
	out := make([]int, 0, n)
	for len(out) < n {
		p := rand.IntN(total)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) generatorRun(w http.ResponseWriter, r *http.Request) {
	var rules Rules
	if err := readJSON(r, &rules); err != nil {
		fail(w, 400, "bad rules")
		return
	}
	if err := rules.check(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	d, err := s.draw(r.Context(), rules)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, d)
}

// GenOptions are the choices of the generator form: only values that occur in the index.
type GenOptions struct {
	Libraries []Ref   `json:"libraries"`
	Genres    []Count `json:"genres"`
	Langs     []Count `json:"langs"` // name: ISO code or "none"
	YearMin   *int16  `json:"yearMin"`
	YearMax   *int16  `json:"yearMax"`
}

type genOptionsCache struct {
	mu   sync.Mutex
	at   time.Time
	scan int64
	opts *GenOptions
}

// reset drops the cached options (a library changed its kind).
func (c *genOptionsCache) reset() {
	c.mu.Lock()
	c.opts = nil
	c.mu.Unlock()
}

// generatorOptions is cached for a minute and until the next finished scan.
func (s *Server) generatorOptions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var scan int64
	if err := s.pool.QueryRow(ctx, `SELECT coalesce(max(id), 0) FROM scan_runs WHERE finished_at IS NOT NULL`).Scan(&scan); err != nil {
		serverError(w, r, err)
		return
	}
	c := &s.genOpts
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.opts != nil && c.scan == scan && time.Since(c.at) < optionsMaxAge {
		writeJSON(w, 200, c.opts)
		return
	}
	o, err := s.loadGenOptions(ctx)
	if err != nil {
		serverError(w, r, err)
		return
	}
	c.opts, c.scan, c.at = o, scan, time.Now()
	writeJSON(w, 200, o)
}

func (s *Server) loadGenOptions(ctx context.Context) (*GenOptions, error) {
	o := &GenOptions{Libraries: []Ref{}, Genres: []Count{}, Langs: []Count{}}
	rows, err := s.pool.Query(ctx, `SELECT id, name FROM libraries WHERE enabled AND kind = 'music' ORDER BY position, name`)
	if err != nil {
		return nil, err
	}
	var ref Ref
	if _, err := pgx.ForEachRow(rows, []any{&ref.ID, &ref.Name}, func() error {
		o.Libraries = append(o.Libraries, ref)
		return nil
	}); err != nil {
		return nil, err
	}
	for _, q := range []struct {
		sql string
		dst *[]Count
	}{
		{`SELECT f.genre, count(*) FROM folders f WHERE f.is_release AND f.genre IS NOT NULL AND ` + musicOnly + ` GROUP BY f.genre ORDER BY count(*) DESC, f.genre`, &o.Genres},
		{`SELECT coalesce(f.lang, '` + langNone + `'), count(*) FROM folders f WHERE f.is_release AND ` + musicOnly + ` GROUP BY f.lang ORDER BY f.lang IS NULL, count(*) DESC, f.lang`, &o.Langs},
	} {
		rows, err := s.pool.Query(ctx, q.sql)
		if err != nil {
			return nil, err
		}
		var c Count
		if _, err := pgx.ForEachRow(rows, []any{&c.Name, &c.Count}, func() error {
			*q.dst = append(*q.dst, c)
			return nil
		}); err != nil {
			return nil, err
		}
	}
	err = s.pool.QueryRow(ctx, `SELECT min(f.rel_year), max(f.rel_year) FROM folders f WHERE f.is_release AND f.rel_year > 0 AND `+musicOnly).Scan(&o.YearMin, &o.YearMax)
	return o, err
}
