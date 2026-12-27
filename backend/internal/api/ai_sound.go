package api

import (
	"cmp"
	"context"
	"log/slog"
	"math"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"plainaudiofs/internal/embed"
)

// The sound of every analysed release in short, kept in memory with the atlas: its vector in the
// main directions of the collection (layoutDims numbers instead of 512: neighbours, labels and
// artists come out the same) and where it stands between calm and energetic, bright and dark, …
// What compares labels, artists, genres and listeners works on this.

// moodAxes are the scales a sound is put on, each between two groups of descriptions. A sound
// counts for a side by the two descriptions it is most like: what is energetic about punk is
// something else than what is energetic about goa.
var moodAxes = []struct {
	ID       string
	Low, Top []string
}{
	{"energy",
		[]string{"calm slow quiet music", "ambient music without drums", "soft relaxing background music", "slow downtempo music", "sleepy peaceful music", "a slow ballad", "laid back chillout beats"},
		[]string{"energetic fast dance music", "driving uptempo music with powerful drums", "high energy peak time club music", "fast drum and bass with heavy breakbeats", "loud aggressive music", "fast punk rock with distorted guitars", "hard pounding kick drum", "frantic jungle breakbeats"}},
	{"dark",
		[]string{"bright happy music", "cheerful uplifting feel-good music", "sunny joyful music in a major key", "warm positive summer music"},
		[]string{"dark gloomy music", "sinister ominous atmosphere", "sad melancholic music in a minor key", "eerie cold industrial sounds"}},
	{"vocal",
		[]string{"instrumental music without vocals", "an instrumental electronic track", "purely instrumental dub mix", "instrumental beat with no singing"},
		[]string{"a song with a lead singer", "female vocals singing lyrics", "male vocals singing lyrics", "rap vocals", "a person singing"}},
	{"melodic",
		[]string{"hypnotic repetitive minimal loops", "monotonous percussive groove without melody", "stripped down minimal techno loop", "repetitive drum loop"},
		[]string{"melodic music with a memorable melody", "emotional chords and harmonies", "a song with verse and chorus", "rich melodic piano and strings"}},
}

const moodCount = 4 // len(moodAxes)

// moodScale puts a sound on the axes: 0..100, its place among the sample of the atlas (50 = half
// of the collection lies below).
type moodScale struct {
	axes [moodCount]moodAxis
}

type moodAxis struct {
	low, top []moodPrompt
	sorted   []float32 // the scores of the sample
}

type moodPrompt struct {
	v        []float32
	mean, sd float32 // of its similarity to the sample
}

func (s *Server) newMoodScale(ctx context.Context, sample [][]float32) (*moodScale, error) {
	var texts []string
	for _, a := range moodAxes {
		texts = append(append(texts, a.Low...), a.Top...)
	}
	vecs, err := s.emb.Texts(ctx, texts)
	if err != nil {
		return nil, err
	}
	next := func(n int) []moodPrompt {
		out := make([]moodPrompt, n)
		for i := range out {
			v := vecs[i]
			toUnit(v)
			var sum, sq float64
			for _, x := range sample {
				d := float64(dot(x, v))
				sum += d
				sq += d * d
			}
			mean := sum / float64(len(sample))
			sd := math.Sqrt(max(0, sq/float64(len(sample))-mean*mean))
			out[i] = moodPrompt{v, float32(mean), float32(max(sd, 1e-6))}
		}
		vecs = vecs[n:]
		return out
	}
	m := &moodScale{}
	for i, a := range moodAxes {
		ax := moodAxis{low: next(len(a.Low)), top: next(len(a.Top))}
		ax.sorted = make([]float32, len(sample))
		for j, x := range sample {
			ax.sorted[j] = ax.score(x)
		}
		slices.Sort(ax.sorted)
		m.axes[i] = ax
	}
	return m, nil
}

func (a *moodAxis) score(v []float32) float32 {
	side := func(ps []moodPrompt) float32 {
		b1, b2 := float32(math.Inf(-1)), float32(math.Inf(-1))
		for _, p := range ps {
			z := (dot(v, p.v) - p.mean) / p.sd
			if z > b1 {
				b1, b2 = z, b1
			} else if z > b2 {
				b2 = z
			}
		}
		return (b1 + b2) / 2
	}
	return side(a.top) - side(a.low)
}

func (m *moodScale) of(v []float32) (out [moodCount]uint8) {
	for i := range m.axes {
		a := &m.axes[i]
		s := a.score(v)
		lo, _ := slices.BinarySearch(a.sorted, s)
		hi := lo
		for hi < len(a.sorted) && a.sorted[hi] == s {
			hi++
		}
		out[i] = uint8(50*float64(lo+hi)/float64(len(a.sorted)) + 0.5) // the middle of equal ones
	}
	return out
}

// soundStore holds the releases of the atlas in columns.
type soundStore struct {
	dims   int
	basis  *basis
	ids    []int64
	q      []float32 // dims per release, unit length
	c      []uint16  // cluster
	genre  []int32   // index into genres; 0: none
	label  []int64   // 0: none
	artist []int64
	mood   [][moodCount]uint8 // nil: the embedder did not answer
	genres []string
	index  map[int64]int32

	misfits []genreMisfit
	labels  *soundGroups
	artists *soundGroups
}

func newSoundStore(b *basis) *soundStore {
	return &soundStore{dims: len(b.comps), basis: b}
}

func (st *soundStore) add(x atlasRelease, q []float32, c int, genre int32, mood [moodCount]uint8, moods bool) {
	st.ids, st.c, st.genre = append(st.ids, x.ID), append(st.c, uint16(c)), append(st.genre, genre)
	st.label, st.artist = append(st.label, x.labelID), append(st.artist, x.artistID)
	st.q = append(st.q, q...)
	if moods {
		st.mood = append(st.mood, mood)
	}
}

func (st *soundStore) at(i int) []float32 { return st.q[i*st.dims : (i+1)*st.dims] }

// parallel calls f for parts of 0..n on half of the cores: the server goes on answering meanwhile.
func parallel(n int, f func(from, to int)) {
	part := min(512, max(1, n/64))
	var wg sync.WaitGroup
	next := make(chan int)
	for range max(1, runtime.NumCPU()/2) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for from := range next {
				f(from, min(n, from+part))
			}
		}()
	}
	for from := 0; from < n; from += part {
		next <- from
	}
	close(next)
	wg.Wait()
}

// dot4 is dot, four numbers at a time.
func dot4(a, b []float32) float32 {
	var s0, s1, s2, s3 float32
	b = b[:len(a)]
	i := 0
	for ; i+4 <= len(a); i += 4 {
		x, y := a[i:i+4:i+4], b[i:i+4:i+4]
		s0 += x[0] * y[0]
		s1 += x[1] * y[1]
		s2 += x[2] * y[2]
		s3 += x[3] * y[3]
	}
	for ; i < len(a); i++ {
		s0 += a[i] * b[i]
	}
	return s0 + s1 + s2 + s3
}

// ---------- genres: tag against sound ----------

// genreMisfit is a release whose neighbours in sound nearly all carry another genre.
type genreMisfit struct {
	i     int32 // in the store
	genre int32 // what the neighbours are tagged
	votes uint8 // of misfitK
}

const (
	misfitK     = 15
	misfitVotes = 13
)

// findMisfits compares the genre of every release with the misfitK releases of other labels and
// artists that sound most like it. The neighbours are looked for in the groups nearest to the
// release (k-means), not in the whole collection.
func (st *soundStore) findMisfits(ctx context.Context) {
	n := len(st.ids)
	if n <= misfitK {
		return
	}
	step := max(1, n/6000)
	var sample [][]float32
	for i := 0; i < n; i += step {
		sample = append(sample, st.at(i))
	}
	k := min(128, max(1, n/500))
	_, cents := kmeans(sample, k, 8)
	k = len(cents)
	probe := min(k, 6)
	near := make([][]int32, n) // the groups nearest to each release
	parallel(n, func(from, to int) {
		for i := from; i < to; i++ {
			order := make([]int32, k)
			d := make([]float32, k)
			for c := range cents {
				order[c], d[c] = int32(c), dot(st.at(i), cents[c])
			}
			slices.SortFunc(order, func(a, b int32) int { return cmp.Compare(d[b], d[a]) })
			near[i] = slices.Clone(order[:probe])
		}
	})
	members := make([][]int32, k)
	for i := range near {
		members[near[i][0]] = append(members[near[i][0]], int32(i))
	}
	// the vectors of a group one after the other: read straight through, not all over the memory
	packed := make([][]float32, k)
	parallel(k, func(from, to int) {
		for c := from; c < to; c++ {
			for _, i := range members[c] {
				packed[c] = append(packed[c], st.at(int(i))...)
			}
		}
	})
	// spellings of one genre count together
	fold := make([]string, len(st.genres))
	for i, g := range st.genres {
		fold[i] = strings.ToLower(g)
	}
	var mu sync.Mutex
	parallel(n, func(from, to int) {
		type hit struct {
			i int32
			s float32
		}
		var out []genreMisfit
		best := make([]hit, 0, misfitK+1)
		for i := from; i < to; i++ {
			own := st.genre[i]
			if own == 0 || ctx.Err() != nil {
				continue
			}
			best = best[:0]
			q := st.at(i)
			for _, c := range near[i] {
				for m, j := range members[c] {
					s := dot4(q, packed[c][m*st.dims:(m+1)*st.dims])
					if len(best) == misfitK && s <= best[misfitK-1].s {
						continue
					}
					if int(j) == i || st.genre[j] == 0 || (st.label[j] != 0 && st.label[j] == st.label[i]) || (st.artist[j] != 0 && st.artist[j] == st.artist[i]) {
						continue
					}
					at := len(best)
					for at > 0 && best[at-1].s < s {
						at--
					}
					best = slices.Insert(best, at, hit{j, s})
					if len(best) > misfitK {
						best = best[:misfitK]
					}
				}
			}
			if len(best) < misfitK {
				continue
			}
			votes := map[string]int{}
			for _, h := range best {
				votes[fold[st.genre[h.i]]]++
			}
			for g, v := range votes {
				// "Psychedelic Rock" among "Rock" is no contradiction
				if v < misfitVotes || strings.Contains(fold[own], g) || strings.Contains(g, fold[own]) {
					continue
				}
				for _, h := range best {
					if fold[st.genre[h.i]] == g {
						out = append(out, genreMisfit{int32(i), st.genre[h.i], uint8(v)})
						break
					}
				}
			}
		}
		mu.Lock()
		st.misfits = append(st.misfits, out...)
		mu.Unlock()
	})
	slices.SortFunc(st.misfits, func(a, b genreMisfit) int {
		return cmp.Or(cmp.Compare(b.votes, a.votes), cmp.Compare(st.ids[b.i], st.ids[a.i])) // the newest first
	})
}

// ---------- labels and artists ----------

// soundGroups is the sound of each label (or artist): the mean of its releases.
type soundGroups struct {
	ids   []int64
	n     []int32
	cent  []float32 // dims per group, unit length
	sig   []float32 // 0..1: how alike its releases sound
	index map[int64]int
}

const groupMin = 4 // releases a label or artist needs to be compared with others

func (st *soundStore) group(of []int64) *soundGroups {
	g := &soundGroups{index: map[int64]int{}}
	for i, id := range of {
		if id == 0 {
			continue
		}
		k, ok := g.index[id]
		if !ok {
			k = len(g.ids)
			g.index[id] = k
			g.ids, g.n = append(g.ids, id), append(g.n, 0)
			g.cent = append(g.cent, make([]float32, st.dims)...)
		}
		g.n[k]++
		c := g.cent[k*st.dims : (k+1)*st.dims]
		for d, x := range st.at(i) {
			c[d] += x
		}
	}
	g.sig = make([]float32, len(g.ids))
	for k := range g.ids {
		c, n := g.cent[k*st.dims:(k+1)*st.dims], float64(g.n[k])
		if n > 1 {
			// the mean similarity of two of its releases; its root is the length of the mean
			// vector without what a few releases share by chance
			g.sig[k] = float32(math.Sqrt(min(1, max(0, (float64(dot(c, c))-n)/(n*(n-1))))))
		}
		toUnit(c)
	}
	return g
}

type groupHit struct {
	k     int
	score float32
}

// nearestGroups: the groups that sound most like vector v, those with at least groupMin releases.
func (g *soundGroups) nearest(v []float32, skip, n int) []groupHit {
	var hits []groupHit
	dims := len(v)
	for k := range g.ids {
		if k != skip && g.n[k] >= groupMin {
			hits = append(hits, groupHit{k, dot(v, g.cent[k*dims:(k+1)*dims])})
		}
	}
	slices.SortFunc(hits, func(a, b groupHit) int { return cmp.Compare(b.score, a.score) })
	return hits[:min(n, len(hits))]
}

// noName: labels and artists that stand for "several" or "unknown" have no sound of their own.
func noName(name string) bool {
	switch strings.Trim(strings.ToLower(strings.NewReplacer("_", " ", "/", " ", ".", "").Replace(name)), " -") {
	case "", "va", "v a", "various", "various artists", "na", "n a", "none", "unknown", "unknown artist", "unknown label", "not on label", "self released", "self-released", "white label", "whitelabel", "promo":
		return true
	}
	return false
}

// codeName: labels read off a directory name that are rather a piece of a catalogue number.
func codeName(name string) bool {
	return len([]rune(name)) < 2 || strings.Trim(name, "0123456789") == ""
}

// SoundGroup is a label or an artist by its sound.
type SoundGroup struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Releases  int     `json:"releases"`        // analysed ones
	Signature float32 `json:"signature"`       // 0..1: how alike they sound
	Score     float32 `json:"score,omitempty"` // how much like the one asked for
}

func (s *Server) groupNames(ctx context.Context, table string, ids []int64) (map[int64]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name FROM `+table+` WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

func (s *Server) namedGroups(ctx context.Context, table string, g *soundGroups, hits []groupHit, n int) ([]SoundGroup, error) {
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i] = g.ids[h.k]
	}
	names, err := s.groupNames(ctx, table, ids)
	if err != nil {
		return nil, err
	}
	out := []SoundGroup{}
	for _, h := range hits {
		if name, ok := names[g.ids[h.k]]; ok && !noName(name) && !(table == "labels" && codeName(name)) && len(out) < n {
			out = append(out, SoundGroup{ID: g.ids[h.k], Name: name, Releases: int(g.n[h.k]), Signature: g.sig[h.k], Score: h.score})
		}
	}
	return out, nil
}

// signatureMin: releases a label or artist needs in the lists of the clearest and most varied.
const signatureMin = 15

type atlasSignatures struct {
	Clear  []SoundGroup `json:"clear"`
	Varied []SoundGroup `json:"varied"`
}

func (s *Server) signatures(ctx context.Context, table string, g *soundGroups) (out atlasSignatures, err error) {
	var hits []groupHit
	for k := range g.ids {
		if g.n[k] >= signatureMin {
			hits = append(hits, groupHit{k: k})
		}
	}
	slices.SortFunc(hits, func(a, b groupHit) int { return cmp.Compare(g.sig[b.k], g.sig[a.k]) })
	if out.Clear, err = s.namedGroups(ctx, table, g, hits[:min(40, len(hits))], 15); err != nil {
		return out, err
	}
	slices.Reverse(hits)
	out.Varied, err = s.namedGroups(ctx, table, g, hits[:min(40, len(hits))], 15)
	return out, err
}

// groupSound (GET /api/ai/labels/{id}, /api/ai/artists/{id}): how a label or an artist sounds and
// which ones sound like it. releases 0: nothing analysed (or the atlas is not computed yet).
func (s *Server) groupSound(table string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok {
			fail(w, http.StatusBadRequest, "invalid id")
			return
		}
		type answer struct {
			Releases  int          `json:"releases"`
			Signature float32      `json:"signature"`
			Moods     []int        `json:"moods,omitempty"` // as moodAxes
			Similar   []SoundGroup `json:"similar"`
		}
		out := answer{Similar: []SoundGroup{}}
		st := s.sounds()
		if st == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		g, col := st.labels, st.label
		if table == "artists" {
			g, col = st.artists, st.artist
		}
		k, ok := g.index[id]
		if !ok {
			writeJSON(w, http.StatusOK, out)
			return
		}
		names, err := s.groupNames(r.Context(), table, []int64{id})
		if err != nil {
			serverError(w, r, err)
			return
		}
		if noName(names[id]) {
			writeJSON(w, http.StatusOK, out)
			return
		}
		out.Releases, out.Signature = int(g.n[k]), g.sig[k]
		var of []int32
		for i, x := range col {
			if x == id {
				of = append(of, int32(i))
			}
		}
		out.Moods = st.meanMood(of, nil)
		if out.Similar, err = s.namedGroups(r.Context(), table, g, g.nearest(g.cent[k*st.dims:(k+1)*st.dims], k, 30), 12); err != nil {
			serverError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// meanMood: the mean place of releases on the mood axes (weights: nil = all the same).
func (st *soundStore) meanMood(of []int32, weights []float64) []int {
	if st.mood == nil || len(of) == 0 {
		return nil
	}
	var sum [moodCount]float64
	total := 0.0
	for j, i := range of {
		w := 1.0
		if weights != nil {
			w = weights[j]
		}
		total += w
		for a, m := range st.mood[i] {
			sum[a] += w * float64(m)
		}
	}
	out := make([]int, moodCount)
	for a := range sum {
		out[a] = int(sum[a]/total + 0.5)
	}
	return out
}

func (s *Server) sounds() *soundStore {
	s.atlas.mu.Lock()
	defer s.atlas.mu.Unlock()
	return s.atlas.sound
}

// ---------- the genre check ----------

// aiMisfits (GET /api/ai/misfits?genre=&cursor=): releases whose sound does not fit their genre,
// and what the ones that sound like them are tagged. Only a hint: nothing is changed.
func (s *Server) aiMisfits(w http.ResponseWriter, r *http.Request) {
	type item struct {
		atlasRelease
		Sounds string `json:"sounds"`
		Votes  int    `json:"votes"`
		Of     int    `json:"of"`
	}
	type answer struct {
		Page[item]
		Genres []Count `json:"genres"` // how many of each tagged genre
	}
	out := answer{Page: Page[item]{Items: []item{}}, Genres: []Count{}}
	st := s.sounds()
	if st == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	genre := r.URL.Query().Get("genre")
	counts := map[string]int{}
	var list []genreMisfit
	for _, m := range st.misfits {
		g := st.genres[st.genre[m.i]]
		counts[g]++
		if genre == "" || strings.EqualFold(g, genre) {
			list = append(list, m)
		}
	}
	out.Genres = topCounts(counts, 20)
	total := int64(len(list))
	out.Total = &total
	list, out.Next = cut(list, r)
	ids := make([]int64, len(list))
	for i, m := range list {
		ids[i] = st.ids[m.i]
	}
	rels, err := s.releaseNames(r.Context(), ids)
	if err != nil {
		serverError(w, r, err)
		return
	}
	for _, m := range list {
		if x, ok := rels[st.ids[m.i]]; ok {
			out.Items = append(out.Items, item{x, st.genres[m.genre], int(m.votes), misfitK})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// cut takes one page (?cursor=, ?limit=) of a list computed beforehand and held in memory: the
// cursor is the place in it.
func cut[T any](list []T, r *http.Request) ([]T, *string) {
	from, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
	from = min(max(0, from), len(list))
	list = list[from:]
	n := limit(r, 50, 200)
	if len(list) <= n {
		return list, nil
	}
	next := strconv.Itoa(from + n)
	return list[:n], &next
}

// releaseNames: name, genre and label of releases.
func (s *Server) releaseNames(ctx context.Context, ids []int64) (map[int64]atlasRelease, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.id, r.name, coalesce(r.genre, ''), coalesce(l.name, '')
		FROM folders r LEFT JOIN labels l ON l.id = r.label_id WHERE r.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]atlasRelease{}
	for rows.Next() {
		var x atlasRelease
		if err := rows.Scan(&x.ID, &x.Name, &x.Genre, &x.Label); err != nil {
			return nil, err
		}
		out[x.ID] = x
	}
	return out, rows.Err()
}

// finish computes what is asked of the whole store.
func (st *soundStore) finish(ctx context.Context) {
	st.labels, st.artists = st.group(st.label), st.group(st.artist)
	st.findMisfits(ctx)
	st.index = make(map[int64]int32, len(st.ids))
	for i, id := range st.ids {
		st.index[id] = int32(i)
	}
}

func (s *Server) moods(ctx context.Context, sample [][]float32) *moodScale {
	if len(sample) == 0 || len(sample[0]) != embed.Dim {
		return nil
	}
	m, err := s.newMoodScale(ctx, sample)
	if err != nil {
		slog.Warn("ai atlas: no moods", "err", err)
		return nil
	}
	return m
}
