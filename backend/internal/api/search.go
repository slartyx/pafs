package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/normalize"
)

const maxCount = 10000 // counts above this are reported as 10000 ("10.000+")

// matcher turns a query into LIKE conditions on a search_text column. Words of 3+ characters
// use the trigram index; shorter words only narrow the result. A query of short words only
// becomes a word-prefix match, which is fine on folders/labels/artists but too slow for tracks.
type matcher struct {
	long, short []string
	query       string
}

func newMatcher(q string) matcher {
	m := matcher{query: normalize.Fold(q)}
	for _, t := range normalize.Tokens(q) {
		if utf8.RuneCountInString(t) >= 3 {
			m.long = append(m.long, t)
		} else {
			m.short = append(m.short, t)
		}
	}
	if len(m.long)+len(m.short) > 12 { // bound the query
		m.long, m.short = m.long[:min(len(m.long), 12)], nil
	}
	return m
}

func (m matcher) empty() bool     { return len(m.long) == 0 && len(m.short) == 0 }
func (m matcher) shortOnly() bool { return len(m.long) == 0 && len(m.short) > 0 }

// where returns "col LIKE $n AND ..." with args numbered from start.
func (m matcher) where(col string, start int) (string, []any) {
	var parts []string
	var args []any
	for _, t := range m.long {
		args = append(args, "%"+normalize.EscapeLike(t)+"%")
		parts = append(parts, fmt.Sprintf("%s LIKE $%d", col, start+len(args)-1))
	}
	for _, t := range m.short {
		e := normalize.EscapeLike(t)
		if m.shortOnly() {
			args = append(args, e+"%", "% "+e+"%")
			parts = append(parts, fmt.Sprintf("(%s LIKE $%d OR %s LIKE $%d)", col, start+len(args)-2, col, start+len(args)-1))
		} else {
			args = append(args, "%"+e+"%")
			parts = append(parts, fmt.Sprintf("%s LIKE $%d", col, start+len(args)-1))
		}
	}
	return strings.Join(parts, " AND "), args
}

// contains returns "col LIKE '%word%' AND ..." for every folded word of q (plain substring match,
// "20" finds "2008-01" and "Area_20"), args numbered from start; "" when q has no words.
func contains(col, q string, start int) (string, []any) {
	words := normalize.Tokens(q)
	if len(words) > 12 {
		words = words[:12]
	}
	var parts []string
	var args []any
	for _, t := range words {
		args = append(args, "%"+normalize.EscapeLike(t)+"%")
		parts = append(parts, fmt.Sprintf("%s LIKE $%d", col, start+len(args)-1))
	}
	return strings.Join(parts, " AND "), args
}

func (s *Server) countUpTo(ctx context.Context, from, where string, args []any) *int64 {
	var n int64
	err := s.pool.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM (SELECT 1 %s WHERE %s LIMIT %d) x`, from, where, maxCount), args...).Scan(&n)
	if err != nil {
		return nil
	}
	return &n
}

func (s *Server) releasePage(ctx context.Context, m matcher, sort string, c cursor, has bool, n int) (Page[Folder], error) {
	cond, args := m.where("f.search_text", 1)
	cond = "f.has_audio AND NOT f.is_disc AND " + cond
	var total *int64
	done := make(chan struct{})
	if !has {
		go func() {
			defer close(done)
			total = s.countUpTo(ctx, "FROM folders f", cond, args)
		}()
	} else {
		close(done)
	}
	defer func() { <-done }()
	p, err := s.folderPage(ctx, "", cond, args, sort, c, has, n)
	if err != nil {
		return Page[Folder]{}, err
	}
	<-done
	p.Total = total
	return p, nil
}

func (s *Server) trackPage(ctx context.Context, m matcher, sort string, c cursor, has bool, n int) (Page[Track], error) {
	if m.shortOnly() {
		zero := int64(0)
		return Page[Track]{Items: []Track{}, Total: &zero}, nil
	}
	cond, args := m.where("t.search_text", 1)
	if sort == "date" {
		// newest dir first: every match is joined and sorted (the a–z order below reads one page)
		var total *int64
		if !has {
			total = s.countUpTo(ctx, "FROM tracks t", cond, args)
		}
		p, err := s.trackSortPage(ctx, "", cond, args, sort, c, has, n)
		p.Total = total
		return p, err
	}
	// LIMIT inside, join outside: the folder join then touches one page, not every match
	inner := fmt.Sprintf(`SELECT * FROM tracks t WHERE %s ORDER BY t.sort_key, t.id LIMIT $%d`, cond, len(args)+1)
	qargs := append(args[:len(args):len(args)], n+1)
	if has {
		k := len(args)
		inner = fmt.Sprintf(`SELECT * FROM tracks t WHERE %s AND (t.sort_key, t.id) > ($%d, $%d) ORDER BY t.sort_key, t.id LIMIT $%d`, cond, k+1, k+2, k+3)
		qargs = append(args[:len(args):len(args)], c.K, c.I, n+1)
	}
	var total *int64
	done := make(chan struct{})
	if !has {
		go func() {
			defer close(done)
			total = s.countUpTo(ctx, "FROM tracks t", cond, args)
		}()
	} else {
		close(done)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+trackCols+` FROM (`+inner+`) t JOIN folders f ON f.id = t.folder_id
		LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id ORDER BY t.sort_key, t.id`, qargs...)
	var items []Track
	if err == nil {
		items, err = pgx.CollectRows(rows, scanTrack)
	}
	<-done
	if err != nil {
		return Page[Track]{}, err
	}
	p := page(items, n, func(t Track) cursor { return cursor{K: t.sortKey, I: t.ID} })
	p.Total = total
	return p, nil
}

// topEntities ranks artists or labels by trigram similarity.
func (s *Server) topEntities(ctx context.Context, table string, m matcher, n int) ([]Entity, error) {
	cond, args := m.where("search_text", 2)
	code := "NULL::text"
	if table == "labels" {
		code = "code"
	}
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`SELECT id, name, %s, release_count, latest_at, sort_name FROM %s
		WHERE release_count > 0 AND %s ORDER BY similarity(search_text, $1) DESC, release_count DESC, sort_name LIMIT %d`,
		code, table, cond, n), append([]any{m.query}, args...)...)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, scanEntity)
	if items == nil {
		items = []Entity{}
	}
	return items, err
}

type SearchResult struct {
	Query    string       `json:"query"`
	Releases Page[Folder] `json:"releases"`
	Tracks   Page[Track]  `json:"tracks"`
	Artists  []Entity     `json:"artists"`
	Labels   []Entity     `json:"labels"`
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	m := newMatcher(q)
	res := SearchResult{Query: q, Releases: Page[Folder]{Items: []Folder{}}, Tracks: Page[Track]{Items: []Track{}},
		Artists: []Entity{}, Labels: []Entity{}}
	if m.empty() {
		writeJSON(w, 200, res)
		return
	}
	// the four parts are independent: run them on separate connections at the same time
	ctx := r.Context()
	n := limit(r, 100, 500)
	errs := make([]error, 4)
	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); res.Releases, errs[0] = s.releasePage(ctx, m, "name", cursor{}, false, n) }()
	go func() { defer wg.Done(); res.Tracks, errs[1] = s.trackPage(ctx, m, "name", cursor{}, false, n) }()
	go func() { defer wg.Done(); res.Artists, errs[2] = s.topEntities(ctx, "artists", m, 8) }()
	go func() { defer wg.Done(); res.Labels, errs[3] = s.topEntities(ctx, "labels", m, 8) }()
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) searchReleases(w http.ResponseWriter, r *http.Request) {
	m := newMatcher(r.URL.Query().Get("q"))
	c, has, err := readCursor(r)
	if err != nil || m.empty() {
		fail(w, 400, "bad request")
		return
	}
	p, err := s.releasePage(r.Context(), m, listSort(r, "name", "date"), c, has, limit(r, 200, 1000))
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) searchTracks(w http.ResponseWriter, r *http.Request) {
	m := newMatcher(r.URL.Query().Get("q"))
	c, has, err := readCursor(r)
	if err != nil || m.empty() {
		fail(w, 400, "bad request")
		return
	}
	p, err := s.trackPage(r.Context(), m, listSort(r, "name", "date"), c, has, limit(r, 200, 1000))
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}
