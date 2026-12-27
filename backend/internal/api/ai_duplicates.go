package api

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"

	"sync"
	"time"
)

// The same recording on several releases, found by sound: the vectors of the middle 30 seconds
// nearly the same and the length too, whatever the titles say. From that: releases that are there
// twice and releases that lie completely inside another one. Only shown, nothing is deleted.
// Another edit of a track has another middle: it is not found.

const (
	dupCos    = 0.995            // similarity from which two tracks are the same recording
	dupLength = 2000             // ms their lengths may differ
	dupMin    = 45000            // ms: shorter ones (intros, skits, silence) are too alike
	dupDims   = 24               // main directions compared first
	dupPairs  = 3_000_000        // more candidates than that: something is wrong, the rest is left out
	dupTTL    = 24 * time.Hour   // computed on a visit when older
	dupLimit  = 20 * time.Minute // for one computation
)

type dupCache struct {
	mu      sync.Mutex
	running bool
	err     string
	data    *duplicates
}

type duplicates struct {
	at     time.Time
	same   []dupRelease // two releases with the same recordings
	inside []dupRelease // every track of A is on B, which has more
	tracks [][]int64    // the tracks of one recording, on at least two releases
}

type dupRelease struct {
	a, b   int64
	tracks int   // of a
	bytes  int64 // of a (the smaller one)
}

// aiDuplicates (GET /api/ai/duplicates?kind=same|inside|tracks&cursor=): starts the comparison
// when there is none or it is old (?fresh=1, admins: anew) and answers what is there; running
// tells to ask again.
func (s *Server) aiDuplicates(w http.ResponseWriter, r *http.Request) {
	if s.emb == nil {
		fail(w, http.StatusConflict, "ai search is off")
		return
	}
	fresh := r.URL.Query().Get("fresh") == "1" && currentUser(r).IsAdmin
	s.dupes.mu.Lock()
	d := s.dupes.data
	if !s.dupes.running && (d == nil && s.dupes.err == "" || fresh || (d != nil && time.Since(d.at) > dupTTL)) {
		s.dupes.running, s.dupes.err = true, ""
		go s.refreshDuplicates()
	}
	running, errText := s.dupes.running, s.dupes.err
	s.dupes.mu.Unlock()

	type pair struct {
		A      atlasRelease `json:"a"`
		B      atlasRelease `json:"b"`
		Tracks int          `json:"tracks"`
		Bytes  int64        `json:"bytes"`
	}
	type group struct {
		Count  int     `json:"count"` // all of them; Tracks: at most 12
		Tracks []Track `json:"tracks"`
	}
	type answer struct {
		Running  bool           `json:"running"`
		Error    string         `json:"error,omitempty"`
		Computed *time.Time     `json:"computed"`
		Counts   map[string]int `json:"counts"`
		Bytes    int64          `json:"bytes"` // what the second copies (same) take
		Pairs    []pair         `json:"pairs"`
		Groups   []group        `json:"groups"`
		Next     *string        `json:"next"`
	}
	out := answer{Running: running, Error: errText, Counts: map[string]int{}, Pairs: []pair{}, Groups: []group{}}
	if d == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Computed = &d.at
	out.Counts = map[string]int{"same": len(d.same), "inside": len(d.inside), "tracks": len(d.tracks)}
	for _, x := range d.same {
		out.Bytes += x.bytes
	}
	switch kind := r.URL.Query().Get("kind"); kind {
	case "", "same", "inside":
		list := d.same
		if kind == "inside" {
			list = d.inside
		}
		list, out.Next = cut(list, r)
		var ids []int64
		for _, x := range list {
			ids = append(ids, x.a, x.b)
		}
		names, err := s.releaseNames(r.Context(), ids)
		if err != nil {
			serverError(w, r, err)
			return
		}
		for _, x := range list {
			a, okA := names[x.a]
			b, okB := names[x.b]
			if okA && okB { // else gone since
				out.Pairs = append(out.Pairs, pair{a, b, x.tracks, x.bytes})
			}
		}
	case "tracks":
		var list [][]int64
		list, out.Next = cut(d.tracks, r)
		var ids []int64
		for _, g := range list {
			ids = append(ids, g[:min(12, len(g))]...)
		}
		tracks, err := s.queryTracks(r.Context(), `WHERE t.id = ANY($1)`, ids)
		if err != nil {
			serverError(w, r, err)
			return
		}
		byID := map[int64]Track{}
		for _, t := range tracks {
			byID[t.ID] = t
		}
		for _, g := range list {
			x := group{Count: len(g), Tracks: []Track{}}
			for _, id := range g[:min(12, len(g))] {
				if t, ok := byID[id]; ok {
					x.Tracks = append(x.Tracks, t)
				}
			}
			if len(x.Tracks) > 1 {
				out.Groups = append(out.Groups, x)
			}
		}
	default:
		fail(w, http.StatusBadRequest, "kind must be same, inside or tracks")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) refreshDuplicates() {
	ctx, cancel := context.WithTimeout(context.Background(), dupLimit)
	defer cancel()
	d, err := s.findDuplicates(ctx)
	s.dupes.mu.Lock()
	defer s.dupes.mu.Unlock()
	s.dupes.running = false
	if err != nil {
		slog.Warn("ai atlas: duplicates", "err", err)
		s.dupes.err = "the comparison failed (see the server log)"
		return
	}
	s.dupes.data = d
}

type dupTrack struct {
	id, release int64
	ms          int32
}

func (s *Server) findDuplicates(ctx context.Context) (*duplicates, error) {
	t0 := time.Now()
	if err := s.refreshAtlas(ctx, false); err != nil { // for the main directions
		return nil, err
	}
	d := &duplicates{at: time.Now()}
	st := s.sounds()
	if st == nil {
		return d, nil // nothing analysed
	}
	b := &basis{mean: st.basis.mean, comps: st.basis.comps[:min(dupDims, len(st.basis.comps))]}
	dims := len(b.comps)

	rows, err := s.pool.Query(ctx, `
		SELECT t.id, coalesce(p.id, f.id), t.duration_ms, e.v::real[] FROM emb_clap e
		JOIN tracks t ON t.id = e.track_id JOIN folders f ON f.id = t.folder_id
		LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id
		WHERE t.duration_ms >= $1 AND `+musicOnly, dupMin)
	if err != nil {
		return nil, err
	}
	var tracks []dupTrack
	var q []float32
	const part = 4096
	vecs := make([][]float32, 0, part)
	flush := func() {
		at := len(q)
		q = append(q, make([]float32, len(vecs)*dims)...)
		parallel(len(vecs), func(from, to int) {
			for i := from; i < to; i++ {
				toUnit(vecs[i])
				b.project(vecs[i], q[at+i*dims:at+(i+1)*dims])
			}
		})
		vecs = vecs[:0]
	}
	for rows.Next() {
		var t dupTrack
		var v []float32
		if err := rows.Scan(&t.id, &t.release, &t.ms, &v); err != nil {
			rows.Close()
			return nil, err
		}
		if len(v) != len(b.mean) {
			continue
		}
		tracks, vecs = append(tracks, t), append(vecs, v)
		if len(vecs) == part {
			flush()
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	flush()
	t1 := time.Now()

	// candidates: alike in length and in the main directions (which only shorten distances: no
	// pair is missed)
	order := make([]int32, len(tracks))
	for i := range order {
		order[i] = int32(i)
	}
	slices.SortFunc(order, func(x, y int32) int {
		return cmp.Or(cmp.Compare(tracks[x].ms, tracks[y].ms), cmp.Compare(tracks[x].id, tracks[y].id))
	})
	sorted := make([]float32, len(q)) // in this order: the comparison reads straight through
	ms := make([]int32, len(tracks))
	for i, o := range order {
		copy(sorted[i*dims:(i+1)*dims], q[int(o)*dims:(int(o)+1)*dims])
		ms[i] = tracks[o].ms
	}
	q = nil
	const maxDist = 2 * (1 - dupCos) // squared distance of unit vectors
	var mu sync.Mutex
	var as, bs []int64
	parallel(len(order), func(from, to int) {
		var pa, pb []int64
		for i := from; i < to && ctx.Err() == nil; i++ {
			x := sorted[i*dims : (i+1)*dims]
			for j := i + 1; j < len(ms) && ms[j]-ms[i] <= dupLength; j++ {
				y := sorted[j*dims : (j+1)*dims]
				sum := float32(0)
				for k, xk := range x {
					dk := xk - y[k]
					if sum += dk * dk; sum > maxDist {
						break
					}
				}
				if sum <= maxDist && tracks[order[i]].release != tracks[order[j]].release {
					pa, pb = append(pa, tracks[order[i]].id), append(pb, tracks[order[j]].id)
				}
			}
		}
		mu.Lock()
		if len(as) < dupPairs {
			as, bs = append(as, pa...), append(bs, pb...)
		}
		mu.Unlock()
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sorted = nil
	t2 := time.Now()

	// the whole vectors decide; tracks that are the same recording as a third one belong together
	parent := map[int64]int64{}
	var root func(int64) int64
	root = func(x int64) int64 {
		p, ok := parent[x]
		if !ok || p == x {
			return x
		}
		r := root(p)
		parent[x] = r
		return r
	}
	for i := 0; i < len(as); i += 5000 {
		end := min(len(as), i+5000)
		rows, err := s.pool.Query(ctx, `
			SELECT x.a, x.b FROM unnest($1::bigint[], $2::bigint[]) AS x(a, b)
			JOIN emb_clap a ON a.track_id = x.a JOIN emb_clap b ON b.track_id = x.b
			WHERE a.v <=> b.v <= $3`, as[i:end], bs[i:end], 1-dupCos)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var x, y int64
			if err := rows.Scan(&x, &y); err != nil {
				rows.Close()
				return nil, err
			}
			for _, z := range []int64{x, y} {
				if _, ok := parent[z]; !ok {
					parent[z] = z
				}
			}
			if rx, ry := root(x), root(y); rx != ry {
				parent[max(rx, ry)] = min(rx, ry)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	release := make(map[int64]int64, len(parent))
	for _, t := range tracks {
		if _, ok := parent[t.id]; ok {
			release[t.id] = t.release
		}
	}
	groups := map[int64][]int64{}
	for id := range parent {
		r := root(id)
		groups[r] = append(groups[r], id)
	}
	type pair struct{ a, b int64 }
	shared := map[pair]int{}
	for _, g := range groups {
		slices.Sort(g)
		perRelease := map[int64]int{}
		for _, id := range g {
			perRelease[release[id]]++
		}
		if len(perRelease) < 2 {
			continue
		}
		d.tracks = append(d.tracks, g)
		if len(perRelease) > 60 {
			continue // a jingle, a test tone: says nothing about the releases
		}
		for x, nx := range perRelease {
			for y, ny := range perRelease {
				if x < y {
					shared[pair{x, y}] += min(nx, ny)
				}
			}
		}
	}
	releases := func(g []int64) int {
		seen := map[int64]bool{}
		for _, id := range g {
			seen[release[id]] = true
		}
		return len(seen)
	}
	slices.SortFunc(d.tracks, func(x, y []int64) int {
		return cmp.Or(cmp.Compare(releases(y), releases(x)), cmp.Compare(y[0], x[0]))
	})

	// releases: all tracks (but the very short ones) the same as on the other one
	ids := map[int64]bool{}
	for p := range shared {
		ids[p.a], ids[p.b] = true, true
	}
	type size struct {
		tracks int
		bytes  int64
	}
	sizes := map[int64]size{}
	list := make([]int64, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	rows, err = s.pool.Query(ctx, `
		SELECT coalesce(p.id, f.id), count(*) FILTER (WHERE t.duration_ms IS NULL OR t.duration_ms >= $2), sum(t.size)::bigint
		FROM folders f JOIN tracks t ON t.folder_id = f.id LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id
		WHERE f.id = ANY($1) OR (f.is_disc AND f.parent_id = ANY($1)) GROUP BY 1`, list, dupMin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var x size
		if err := rows.Scan(&id, &x.tracks, &x.bytes); err != nil {
			return nil, err
		}
		sizes[id] = x
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for p, n := range shared {
		a, b := sizes[p.a], sizes[p.b]
		if a.tracks == 0 || b.tracks == 0 {
			continue
		}
		small, big := p.a, p.b
		if a.tracks > b.tracks || (a.tracks == b.tracks && a.bytes > b.bytes) {
			small, big = p.b, p.a
		}
		x := dupRelease{small, big, sizes[small].tracks, sizes[small].bytes}
		switch {
		case n >= sizes[small].tracks && sizes[small].tracks == sizes[big].tracks:
			d.same = append(d.same, x)
		case n >= sizes[small].tracks:
			d.inside = append(d.inside, x)
		}
	}
	most := func(x, y dupRelease) int {
		return cmp.Or(cmp.Compare(y.tracks, x.tracks), cmp.Compare(y.bytes, x.bytes), cmp.Compare(x.a, y.a), cmp.Compare(x.b, y.b))
	}
	slices.SortFunc(d.same, most)
	slices.SortFunc(d.inside, most)
	slog.Info("ai atlas: duplicates", "tracks", len(tracks), "candidates", len(as), "recordings", len(d.tracks), "same", len(d.same), "inside", len(d.inside),
		"read", t1.Sub(t0).Round(time.Millisecond), "compare", t2.Sub(t1).Round(time.Millisecond), "took", time.Since(t0).Round(time.Millisecond))
	return d, nil
}
