package api

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"plainaudiofs/internal/embed"
)

// The ai atlas: what the sound vectors say about the collection. Every analysed release is the
// mean of its tracks' CLAP vectors. A sample of them (picked by a hash of the id: the same ones
// each time, so the map keeps its shape as the collection grows) is laid out on a map (UMAP in
// the main directions of the vectors, see ai_layout.go), grouped into sound clusters (k-means)
// that CLAP itself names by comparing them with a list of descriptions, and searched for bridges
// (the most alike releases across genres) and for how alike each genre sounds; every other release
// is put on the map beside the sample releases nearest to it (ai_map.go). Computed in the
// background a while after the start and again when it is six hours old.

const (
	atlasSample  = 3000 // releases in the clusters and in the layout of the map (the others are placed)
	atlasBridges = 1500 // releases compared pairwise for the bridges
	atlasTTL     = 6 * time.Hour
)

// the words CLAP names a cluster with: genres, moods, instruments and textures
var atlasPrompts = []string{
	"techno", "minimal techno", "dub techno", "acid techno", "hard techno", "industrial techno", "house", "deep house",
	"tech house", "acid house", "electro", "breakbeat", "drum and bass", "jungle", "dubstep", "trance", "ambient",
	"drone", "downtempo", "trip hop", "idm", "glitch", "experimental noise", "minimal electronic", "synth pop",
	"new wave", "post punk", "indie rock", "rock", "punk", "metal", "pop", "hip hop", "rap vocals", "soul", "funk",
	"disco", "jazz", "classical music", "piano", "acoustic guitar", "folk", "reggae", "dub", "world music",
	"dark and hypnotic", "melancholic", "euphoric", "aggressive", "calm and relaxing", "female vocals", "male vocals",
	"lo-fi", "field recordings", "orchestral strings", "heavy bass", "fast tempo", "slow tempo",
}

type atlasRelease struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Genre string `json:"genre,omitempty"`
	Label string `json:"label,omitempty"`
	year  int
	month string
	lib   string
	vec   []float32

	labelID, artistID int64
}

// atlasPoint is a release on the map; label, year, month (of the dir: when it came) and library
// let the map colour and filter it.
type atlasPoint struct {
	ID      int64   `json:"id"`
	X       float32 `json:"x"`
	Y       float32 `json:"y"`
	Cluster int     `json:"c"`
	Name    string  `json:"name"`
	Genre   string  `json:"genre,omitempty"`
	Label   string  `json:"label,omitempty"`
	Year    int     `json:"year,omitempty"`
	Month   string  `json:"month,omitempty"` // "2019-11"
	Lib     string  `json:"lib,omitempty"`
}

// atlasCols reads an atlasRelease (without its vector) from folders r, labels l, libraries lb.
const atlasCols = `r.id, r.name, coalesce(r.genre, ''), coalesce(l.name, ''), coalesce(r.rel_year, 0)::int,
	to_char(r.dir_mtime, 'YYYY-MM'), lb.name, coalesce(r.label_id, 0), coalesce(r.artist_id, 0)`

func (x *atlasRelease) dest() []any {
	return []any{&x.ID, &x.Name, &x.Genre, &x.Label, &x.year, &x.month, &x.lib, &x.labelID, &x.artistID}
}

func (x atlasRelease) point(xy [2]float32, c int) atlasPoint {
	return atlasPoint{ID: x.ID, X: xy[0], Y: xy[1], Cluster: c, Name: x.Name, Genre: x.Genre, Label: x.Label, Year: x.year, Month: x.month, Lib: x.lib}
}

type atlasCluster struct {
	ID       int            `json:"id"`
	Size     int            `json:"size"`
	Tags     []string       `json:"tags,omitempty"` // what CLAP hears in it, most telling first
	Genres   []Count        `json:"genres"`         // the tagged genres in it
	Releases []atlasRelease `json:"releases"`       // the most typical ones
}

type atlasBridge struct {
	A     atlasRelease `json:"a"`
	B     atlasRelease `json:"b"`
	Score float32      `json:"score"` // cosine similarity of the two
}

type atlasGenre struct {
	Name      string  `json:"name"`
	Releases  int     `json:"releases"`
	Coherence float32 `json:"coherence"` // mean similarity to the genre's centre: 1 = all alike
	Sounds    string  `json:"sounds,omitempty"`
}

type atlas struct {
	Model    string         `json:"model"`
	Computed time.Time      `json:"computed"`
	Tracks   int64          `json:"tracks"`   // analysed tracks
	Total    int64          `json:"total"`    // all tracks
	Releases int64          `json:"releases"` // releases with at least one analysed track
	Sample   int            `json:"sample"`   // releases in the clusters and the layout
	Mapped   int            `json:"mapped"`   // releases on the map (GET /api/ai/map)
	Clusters []atlasCluster `json:"clusters"`
	Bridges  []atlasBridge  `json:"bridges"`
	Genres   []atlasGenre   `json:"genres"`
	Labeled  bool           `json:"labeled"` // the clusters have CLAP tags (the embedder answered)

	Labels  atlasSignatures `json:"labels"` // which ones have a clear sound of their own, which do everything
	Artists atlasSignatures `json:"artists"`
}

type atlasCache struct {
	run     sync.Mutex // one computation at a time
	mu      sync.Mutex
	data    []byte // the atlas (GET /api/ai/insights)
	mapData []byte // every release on the map (GET /api/ai/map)
	at      time.Time
	placer  *atlasPlacer // puts releases analysed since on the same map
	sound   *soundStore  // the releases in short, for all comparisons (ai_sound.go)
}

// atlasPlacer puts any release on the map of the atlas: the releases mapped already where they
// are, others between the sample releases nearest to them, in the cluster of the nearest centre.
type atlasPlacer struct {
	basis     *basis
	marks     [][]float32  // the sample in the main directions
	pos       [][2]float32 // and on the map
	centroids [][]float32
	known     map[int64]atlasXYC
}

type atlasXYC struct {
	x, y float32
	c    int
}

// place: x, y (0..1) and cluster of a release with its unit vector.
func (p *atlasPlacer) place(id int64, v []float32) (xy [2]float32, cluster int) {
	if k, ok := p.known[id]; ok {
		return [2]float32{k.x, k.y}, k.c
	}
	q := make([]float32, len(p.basis.comps))
	p.basis.project(v, q)
	return p.between(q), p.cluster(v)
}

// between: the point among the nearest sample releases, the nearer the much more weight.
func (p *atlasPlacer) between(q []float32) (xy [2]float32) {
	var sx, sy, sw float32
	for _, n := range nearestOf(q, p.marks, placeK, -1) {
		w := 1 / (n.d*n.d + 1e-8) // the nearest counts most: few land in the gaps between islands
		sx += w * p.pos[n.i][0]
		sy += w * p.pos[n.i][1]
		sw += w
	}
	if sw == 0 {
		return [2]float32{0.5, 0.5}
	}
	return [2]float32{sx / sw, sy / sw}
}

func (p *atlasPlacer) cluster(v []float32) (c int) {
	best := float32(math.Inf(-1))
	for i, centre := range p.centroids {
		if s := dot(v, centre); s > best {
			best, c = s, i
		}
	}
	return c
}

// releaseVectors: the releases among ids that have sound vectors, with their mean (unit) vector.
func (s *Server) releaseVectors(ctx context.Context, ids []int64) ([]atlasRelease, error) {
	rows, err := s.pool.Query(ctx, `
		WITH v AS (
			SELECT coalesce(p.id, f.id) AS rid, avg(e.v) AS v FROM folders f
			LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id
			JOIN tracks t ON t.folder_id = f.id JOIN emb_clap e ON e.track_id = t.id
			WHERE f.id = ANY($1) OR (f.is_disc AND f.parent_id = ANY($1))
			GROUP BY 1)
		SELECT `+atlasCols+`, v.v::text FROM v JOIN folders r ON r.id = v.rid
		JOIN libraries lb ON lb.id = r.library_id LEFT JOIN labels l ON l.id = r.label_id
		WHERE r.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []atlasRelease
	for rows.Next() {
		var x atlasRelease
		var lit string
		if err := rows.Scan(append(x.dest(), &lit)...); err != nil {
			return nil, err
		}
		if x.vec = parseVector(lit); len(x.vec) == embed.Dim {
			toUnit(x.vec)
			out = append(out, x)
		}
	}
	return out, rows.Err()
}

func (s *Server) placer() *atlasPlacer {
	s.atlas.mu.Lock()
	defer s.atlas.mu.Unlock()
	return s.atlas.placer
}

// aiPlace (POST /api/ai/place {ids}): releases on the map of the atlas, for those with sound
// vectors; nothing before the atlas was computed (GET /api/ai/insights).
func (s *Server) aiPlace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) > 500 {
		fail(w, http.StatusBadRequest, "expected {ids: [...]} with at most 500 ids")
		return
	}
	pl := s.placer()
	out := []atlasPoint{}
	if pl == nil || len(req.IDs) == 0 {
		writeJSON(w, http.StatusOK, out)
		return
	}
	rels, err := s.releaseVectors(r.Context(), req.IDs)
	if err != nil {
		serverError(w, r, err)
		return
	}
	for _, x := range rels {
		xy, c := pl.place(x.ID, x.vec)
		out = append(out, x.point(xy, c))
	}
	writeJSON(w, http.StatusOK, out)
}

// aiInsights (GET /api/ai/insights): the ai atlas; ?fresh=1 (admins) computes it anew.
func (s *Server) aiInsights(w http.ResponseWriter, r *http.Request) { s.serveAtlas(w, r, false) }

// aiMap (GET /api/ai/map): every analysed release on the map, in columns (see atlasMap).
func (s *Server) aiMap(w http.ResponseWriter, r *http.Request) { s.serveAtlas(w, r, true) }

// serveAtlas answers from the last computation; none yet (or ?fresh=1 of an admin): computed now.
// An old one is answered while a new one is computed behind it.
func (s *Server) serveAtlas(w http.ResponseWriter, r *http.Request, points bool) {
	if s.emb == nil {
		fail(w, http.StatusConflict, "ai search is off")
		return
	}
	fresh := r.URL.Query().Get("fresh") == "1" && currentUser(r).IsAdmin
	data, at := s.atlasData(points)
	if fresh || data == nil {
		// the computation goes on when the page is left: the next visit takes its result
		if err := s.refreshAtlas(context.WithoutCancel(r.Context()), fresh); err != nil {
			serverError(w, r, err)
			return
		}
		data, _ = s.atlasData(points)
	} else if time.Since(at) > atlasTTL {
		go func() {
			if err := s.refreshAtlas(context.Background(), false); err != nil {
				slog.Warn("ai atlas", "err", err)
			}
		}()
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

func (s *Server) atlasData(points bool) ([]byte, time.Time) {
	s.atlas.mu.Lock()
	defer s.atlas.mu.Unlock()
	if points {
		return s.atlas.mapData, s.atlas.at
	}
	return s.atlas.data, s.atlas.at
}

// refreshAtlas computes the atlas, one computation at a time: who waited for another one takes
// its result (unless fresh).
func (s *Server) refreshAtlas(ctx context.Context, fresh bool) error {
	asked := time.Now()
	s.atlas.run.Lock()
	defer s.atlas.run.Unlock()
	s.atlas.mu.Lock()
	done := s.atlas.at.After(asked) || (!fresh && s.atlas.data != nil && time.Since(s.atlas.at) < atlasTTL)
	s.atlas.mu.Unlock()
	if done {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	a, m, pl, st, err := s.computeAtlas(ctx)
	if err != nil {
		return err
	}
	ab, err := json.Marshal(a)
	if err != nil {
		return err
	}
	mb, err := json.Marshal(m)
	if err != nil {
		return err
	}
	s.atlas.mu.Lock()
	s.atlas.data, s.atlas.mapData, s.atlas.at, s.atlas.placer, s.atlas.sound = ab, mb, time.Now(), pl, st
	s.atlas.mu.Unlock()
	return nil
}

// StartAtlas computes the atlas a while after the start, so the first visit need not wait.
func (s *Server) StartAtlas(ctx context.Context) {
	if s.emb == nil {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
		if err := s.refreshAtlas(ctx, false); err != nil && ctx.Err() == nil {
			slog.Warn("ai atlas", "err", err)
		}
	}()
}

func (s *Server) computeAtlas(ctx context.Context) (*atlas, *atlasMap, *atlasPlacer, *soundStore, error) {
	t0 := time.Now()
	a := &atlas{Model: embed.Model, Computed: time.Now(), Clusters: []atlasCluster{}, Bridges: []atlasBridge{}, Genres: []atlasGenre{},
		Labels: atlasSignatures{[]SoundGroup{}, []SoundGroup{}}, Artists: atlasSignatures{[]SoundGroup{}, []SoundGroup{}}}
	if err := s.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM emb_clap), (SELECT count(*) FROM tracks t JOIN folders f ON f.id = t.folder_id WHERE `+musicOnly+`)`).Scan(&a.Tracks, &a.Total); err != nil {
		return nil, nil, nil, nil, err
	}
	rows, err := s.pool.Query(ctx, `
		WITH rel AS (
			SELECT coalesce(p.id, f.id) AS rid, e.v FROM emb_clap e
			JOIN tracks t ON t.id = e.track_id JOIN folders f ON f.id = t.folder_id
			LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id WHERE `+musicOnly+`),
		pick AS (SELECT rid FROM rel GROUP BY rid ORDER BY md5(rid::text) LIMIT $1)
		SELECT `+atlasCols+`, avg(rel.v)::text, (SELECT count(DISTINCT rid) FROM rel)
		FROM rel JOIN pick USING (rid) JOIN folders r ON r.id = rel.rid
		JOIN libraries lb ON lb.id = r.library_id LEFT JOIN labels l ON l.id = r.label_id
		GROUP BY r.id, l.id, lb.id`, atlasSample)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var rels []atlasRelease
	for rows.Next() {
		var x atlasRelease
		var lit string
		if err := rows.Scan(append(x.dest(), &lit, &a.Releases)...); err != nil {
			rows.Close()
			return nil, nil, nil, nil, err
		}
		if x.vec = parseVector(lit); len(x.vec) == embed.Dim {
			toUnit(x.vec)
			rels = append(rels, x)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	slices.SortFunc(rels, func(p, q atlasRelease) int { return cmp.Compare(p.ID, q.ID) }) // the same sample, the same picture
	a.Sample = len(rels)
	if len(rels) < 3 {
		return a, newAtlasMap(a.Computed), nil, nil, nil // too few to say anything
	}
	vecs := make([][]float32, len(rels))
	for i := range rels {
		vecs[i] = rels[i].vec
	}

	// the map: the sample laid out by UMAP in its main directions (the others follow below)
	b := pcaBasis(vecs, layoutDims)
	marks := make([][]float32, len(rels))
	for i := range rels {
		marks[i] = make([]float32, len(b.comps))
		b.project(vecs[i], marks[i])
	}
	pos := toUnitSquare(umapLayout(marks))
	k := min(12, max(2, int(math.Round(math.Sqrt(float64(len(rels))/4)))))
	if len(rels) < 2*k {
		k = max(1, len(rels)/2)
	}
	assign, centroids := kmeans(vecs, k, 25)
	pl := &atlasPlacer{basis: b, marks: marks, pos: pos, centroids: centroids, known: map[int64]atlasXYC{}}
	for i, x := range rels {
		pl.known[x.ID] = atlasXYC{pos[i][0], pos[i][1], assign[i]}
	}

	// the clusters, named by CLAP: the descriptions a cluster is more alike than the others are
	var prompts [][]float32
	if pv, err := s.emb.Texts(ctx, atlasPrompts); err == nil {
		for _, v := range pv {
			toUnit(v)
		}
		prompts, a.Labeled = pv, true
	} else {
		slog.Warn("ai atlas: no cluster names", "err", err)
	}
	tagsOf := func(centre []float32, others [][]float32) []string {
		if prompts == nil {
			return nil
		}
		type sc struct {
			i int
			s float32
		}
		var scores []sc
		for i, p := range prompts {
			mean := float32(0)
			for _, o := range others {
				mean += dot(o, p)
			}
			mean /= float32(max(1, len(others)))
			scores = append(scores, sc{i, dot(centre, p) - mean}) // telling, not just generally likely
		}
		slices.SortFunc(scores, func(x, y sc) int { return cmp.Compare(y.s, x.s) })
		var out []string
		for _, x := range scores[:min(3, len(scores))] {
			out = append(out, atlasPrompts[x.i])
		}
		return out
	}
	for c := range k {
		members := []int{}
		genres := map[string]int{}
		for i, ci := range assign {
			if ci == c {
				members = append(members, i)
				if rels[i].Genre != "" {
					genres[rels[i].Genre]++
				}
			}
		}
		if len(members) == 0 {
			continue
		}
		slices.SortFunc(members, func(x, y int) int { return cmp.Compare(dot(vecs[y], centroids[c]), dot(vecs[x], centroids[c])) })
		cl := atlasCluster{ID: c, Size: len(members), Genres: topCounts(genres, 4), Tags: tagsOf(centroids[c], centroids)}
		for _, i := range members[:min(6, len(members))] {
			cl.Releases = append(cl.Releases, atlasRelease{ID: rels[i].ID, Name: rels[i].Name, Genre: rels[i].Genre, Label: rels[i].Label})
		}
		a.Clusters = append(a.Clusters, cl)
	}
	slices.SortFunc(a.Clusters, func(x, y atlasCluster) int { return y.Size - x.Size })

	// the genres: how alike their releases sound, and what CLAP hears in them
	byGenre := map[string][]int{}
	for i, x := range rels {
		if x.Genre != "" {
			byGenre[x.Genre] = append(byGenre[x.Genre], i)
		}
	}
	var centres [][]float32
	var names []string
	for g, idx := range byGenre {
		if len(idx) < 3 {
			continue
		}
		centre := make([]float32, embed.Dim)
		for _, i := range idx {
			for d, v := range vecs[i] {
				centre[d] += v
			}
		}
		toUnit(centre)
		coh := float32(0)
		for _, i := range idx {
			coh += dot(vecs[i], centre)
		}
		a.Genres = append(a.Genres, atlasGenre{Name: g, Releases: len(idx), Coherence: coh / float32(len(idx))})
		centres, names = append(centres, centre), append(names, g)
	}
	for i := range a.Genres {
		j := slices.Index(names, a.Genres[i].Name)
		if t := tagsOf(centres[j], centres); len(t) > 0 {
			a.Genres[i].Sounds = strings.Join(t, ", ")
		}
	}
	slices.SortFunc(a.Genres, func(x, y atlasGenre) int { return cmp.Or(y.Releases-x.Releases, strings.Compare(x.Name, y.Name)) })
	a.Genres = a.Genres[:min(24, len(a.Genres))]

	// bridges: the most alike pairs across genres (both tagged, different genres and labels)
	n := min(len(rels), atlasBridges)
	var bridges []atlasBridge
	for i := 0; i < n; i++ {
		if ctx.Err() != nil {
			break
		}
		for j := i + 1; j < n; j++ {
			p, q := rels[i], rels[j]
			if p.Genre == "" || q.Genre == "" || strings.EqualFold(p.Genre, q.Genre) || (p.Label != "" && p.Label == q.Label) {
				continue
			}
			sim := dot(p.vec, q.vec)
			if len(bridges) < 12 || sim > bridges[len(bridges)-1].Score {
				bridges = append(bridges, atlasBridge{A: strip(p), B: strip(q), Score: sim})
				slices.SortFunc(bridges, func(x, y atlasBridge) int { return cmp.Compare(y.Score, x.Score) })
				bridges = bridges[:min(12, len(bridges))]
			}
		}
	}
	a.Bridges = append(a.Bridges, bridges...)
	t1 := time.Now()

	// every release on the map
	m, st, err := s.mapAll(ctx, a.Computed, pl, s.moods(ctx, vecs))
	if err != nil {
		return nil, nil, nil, nil, err
	}
	a.Mapped = len(m.IDs)
	t2 := time.Now()
	st.finish(ctx)
	if a.Labels, err = s.signatures(ctx, "labels", st.labels); err != nil {
		return nil, nil, nil, nil, err
	}
	if a.Artists, err = s.signatures(ctx, "artists", st.artists); err != nil {
		return nil, nil, nil, nil, err
	}
	// the clusters' sizes: over the whole map, not just the sample
	sizes := make([]int, k)
	for _, c := range m.C {
		sizes[c]++
	}
	for i := range a.Clusters {
		a.Clusters[i].Size = sizes[a.Clusters[i].ID]
	}
	slices.SortFunc(a.Clusters, func(x, y atlasCluster) int { return y.Size - x.Size })
	slog.Info("ai atlas computed", "sample", len(rels), "mapped", a.Mapped, "clusters", k,
		"took", time.Since(t0).Round(time.Millisecond), "map", t2.Sub(t1).Round(time.Millisecond), "compare", time.Since(t2).Round(time.Millisecond), "misfits", len(st.misfits))
	return a, m, pl, st, nil
}

func strip(x atlasRelease) atlasRelease { x.vec = nil; return x }

func topCounts(m map[string]int, n int) []Count {
	out := []Count{}
	for k, v := range m {
		out = append(out, Count{Name: k, Count: v})
	}
	slices.SortFunc(out, func(x, y Count) int { return cmp.Or(cmp.Compare(y.Count, x.Count), strings.Compare(x.Name, y.Name)) })
	return out[:min(n, len(out))]
}

// parseVector reads the pgvector text form "[0.1,0.2,...]".
func parseVector(s string) []float32 {
	s = strings.Trim(s, "[]")
	parts := strings.Split(s, ",")
	v := make([]float32, 0, len(parts))
	for _, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 32)
		if err != nil {
			return nil
		}
		v = append(v, float32(f))
	}
	return v
}

func dot(a, b []float32) float32 {
	s := float32(0)
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func toUnit(v []float32) {
	n := float32(math.Sqrt(float64(dot(v, v))))
	if n == 0 {
		return
	}
	for i := range v {
		v[i] /= n
	}
}

// toUnitSquare scales a layout into 0..1 (a little margin, the same scale on both axes would
// waste the wide map: each axis on its own).
func toUnitSquare(pos [][2]float32) [][2]float32 {
	out := make([][2]float32, len(pos))
	for k := range 2 {
		lo, hi := float32(math.Inf(1)), float32(math.Inf(-1))
		for _, p := range pos {
			lo, hi = min(lo, p[k]), max(hi, p[k])
		}
		span := hi - lo
		for i, p := range pos {
			out[i][k] = 0.5
			if span > 0 {
				out[i][k] = 0.02 + 0.96*(p[k]-lo)/span
			}
		}
	}
	return out
}

// kmeans groups unit vectors by cosine similarity (k-means++ start, fixed seed: the same sample
// gives the same clusters).
func kmeans(vecs [][]float32, k, iters int) ([]int, [][]float32) {
	rng := rand.New(rand.NewPCG(7, 11))
	dim := len(vecs[0])
	cents := [][]float32{append([]float32(nil), vecs[rng.IntN(len(vecs))]...)}
	for len(cents) < k {
		dist := make([]float64, len(vecs))
		sum := 0.0
		for i, v := range vecs {
			best := math.Inf(1)
			for _, c := range cents {
				best = math.Min(best, float64(1-dot(v, c)))
			}
			dist[i] = best * best
			sum += dist[i]
		}
		if sum == 0 {
			break
		}
		r := rng.Float64() * sum
		i := 0
		for ; i < len(dist)-1 && r > dist[i]; i++ {
			r -= dist[i]
		}
		cents = append(cents, append([]float32(nil), vecs[i]...))
	}
	assign := make([]int, len(vecs))
	for range iters {
		changed := false
		for i, v := range vecs {
			best, bi := float32(-2), 0
			for c, cv := range cents {
				if s := dot(v, cv); s > best {
					best, bi = s, c
				}
			}
			if assign[i] != bi {
				assign[i], changed = bi, true
			}
		}
		next := make([][]float32, len(cents))
		for c := range next {
			next[c] = make([]float32, dim)
		}
		for i, v := range vecs {
			for d, x := range v {
				next[assign[i]][d] += x
			}
		}
		for c := range next {
			toUnit(next[c])
			if dot(next[c], next[c]) == 0 {
				next[c] = cents[c] // an empty cluster keeps its centre
			}
		}
		cents = next
		if !changed {
			break
		}
	}
	return assign, cents
}
