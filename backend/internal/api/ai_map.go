package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"plainaudiofs/internal/embed"
)

// Every analysed release on the sound map. A hundred thousand points go to the browser in columns:
// positions as 0..65535, genre, label, library and month as indexes into lists of their values.
// Names come separately when they are shown (POST /api/ai/names); a name search on the map asks
// the server (GET /api/ai/find).

type atlasMap struct {
	Computed time.Time `json:"computed"`
	IDs      []int64   `json:"ids"`
	X        []uint16  `json:"x"` // 0..65535 = 0..1
	Y        []uint16  `json:"y"`
	C        []uint16  `json:"c"`     // cluster
	Genre    []int32   `json:"genre"` // index into Genres; 0: none
	Label    []int32   `json:"label"` // index into Labels; 0: none
	Lib      []int32   `json:"lib"`   // index into Libs
	Year     []int16   `json:"year"`  // 0: unknown
	Month    []int32   `json:"month"` // index into Months: when the dir came, "2019-11"
	Genres   []string  `json:"genres"`
	Labels   []string  `json:"labels"`
	Libs     []string  `json:"libs"`
	Months   []string  `json:"months"`

	Moods map[string][]byte `json:"moods,omitempty"` // axis (moodAxes) -> 0..100 per release, as base64
}

func newAtlasMap(computed time.Time) *atlasMap {
	return &atlasMap{Computed: computed, IDs: []int64{}, X: []uint16{}, Y: []uint16{}, C: []uint16{}, Genre: []int32{}, Label: []int32{},
		Lib: []int32{}, Year: []int16{}, Month: []int32{}, Genres: []string{""}, Labels: []string{""}, Libs: []string{""}, Months: []string{""}}
}

// values numbers the distinct strings of a column; "" is 0.
type values map[string]int32

func (v values) of(s string, list *[]string) int32 {
	if s == "" {
		return 0
	}
	if i, ok := v[s]; ok {
		return i
	}
	i := int32(len(*list))
	*list = append(*list, s)
	v[s] = i
	return i
}

func (m *atlasMap) add(x atlasRelease, xy [2]float32, c int, dict [4]values) {
	q := func(f float32) uint16 { return uint16(min(1, max(0, f))*65535 + 0.5) }
	m.IDs = append(m.IDs, x.ID)
	m.X = append(m.X, q(xy[0]))
	m.Y = append(m.Y, q(xy[1]))
	m.C = append(m.C, uint16(c))
	m.Genre = append(m.Genre, dict[0].of(x.Genre, &m.Genres))
	m.Label = append(m.Label, dict[1].of(x.Label, &m.Labels))
	m.Lib = append(m.Lib, dict[2].of(x.lib, &m.Libs))
	m.Year = append(m.Year, int16(x.year))
	m.Month = append(m.Month, dict[3].of(x.month, &m.Months))
}

// mapAll reads the mean vector of every analysed release and puts it on the map (the sample
// where the layout has it). The releases are read in batches and placed by several goroutines;
// half of the cores, the server goes on answering meanwhile.
func (s *Server) mapAll(ctx context.Context, computed time.Time, pl *atlasPlacer, ms *moodScale) (*atlasMap, *soundStore, error) {
	rows, err := s.pool.Query(ctx, `
		WITH v AS (
			SELECT coalesce(p.id, f.id) AS rid, avg(e.v) AS v FROM emb_clap e
			JOIN tracks t ON t.id = e.track_id JOIN folders f ON f.id = t.folder_id
			LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id WHERE `+musicOnly+`
			GROUP BY 1)
		SELECT `+atlasCols+`, v.v::real[] FROM v JOIN folders r ON r.id = v.rid
		JOIN libraries lb ON lb.id = r.library_id LEFT JOIN labels l ON l.id = r.label_id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	m := newAtlasMap(computed)
	dict := [4]values{{}, {}, {}, {}}
	st := newSoundStore(pl.basis)
	type placed struct {
		xy   [2]float32
		c    int
		q    []float32
		mood [moodCount]uint8
	}
	batch := make([]atlasRelease, 0, 4096)
	out := make([]placed, 4096)
	flush := func() {
		parallel(len(batch), func(from, to int) {
			for i := from; i < to; i++ {
				x := batch[i]
				q := make([]float32, st.dims)
				pl.basis.project(x.vec, q)
				p := placed{q: q}
				if k, ok := pl.known[x.ID]; ok {
					p.xy, p.c = [2]float32{k.x, k.y}, k.c
				} else {
					p.xy, p.c = pl.between(q), pl.cluster(x.vec)
				}
				if ms != nil {
					p.mood = ms.of(x.vec)
				}
				toUnit(q)
				out[i] = p
			}
		})
		for i, x := range batch {
			m.add(x, out[i].xy, out[i].c, dict)
			st.add(x, out[i].q, out[i].c, m.Genre[len(m.Genre)-1], out[i].mood, ms != nil)
		}
		batch = batch[:0]
	}
	for rows.Next() {
		var x atlasRelease
		if err := rows.Scan(append(x.dest(), &x.vec)...); err != nil {
			return nil, nil, err
		}
		if len(x.vec) != embed.Dim {
			continue
		}
		toUnit(x.vec)
		batch = append(batch, x)
		if len(batch) == cap(batch) {
			flush()
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	flush()
	st.genres = m.Genres
	if ms != nil {
		m.Moods = map[string][]byte{}
		for a, ax := range moodAxes {
			col := make([]byte, len(st.mood))
			for i := range st.mood {
				col[i] = st.mood[i][a]
			}
			m.Moods[ax.ID] = col
		}
	}
	// placed once: later questions about them (neighbours, search hits) take this place
	for i, id := range m.IDs {
		pl.known[id] = atlasXYC{float32(m.X[i]) / 65535, float32(m.Y[i]) / 65535, int(m.C[i])}
	}
	return m, st, nil
}

// aiNames (POST /api/ai/names {ids}): the names of releases on the map, for what it shows.
func (s *Server) aiNames(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) > 2000 {
		fail(w, http.StatusBadRequest, "expected {ids: [...]} with at most 2000 ids")
		return
	}
	type named struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	out := []named{}
	rows, err := s.pool.Query(r.Context(), `SELECT id, name FROM folders WHERE id = ANY($1)`, req.IDs)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var n named
		if err := rows.Scan(&n.ID, &n.Name); err != nil {
			serverError(w, r, err)
			return
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// aiFind (GET /api/ai/find?q=): releases whose name matches (at most 5000 ids), to light them up.
func (s *Server) aiFind(w http.ResponseWriter, r *http.Request) {
	m := newMatcher(strings.TrimSpace(r.URL.Query().Get("q")))
	if m.empty() {
		fail(w, http.StatusBadRequest, "expected q")
		return
	}
	cond, args := m.where("f.search_text", 1)
	rows, err := s.pool.Query(r.Context(), `SELECT f.id FROM folders f WHERE f.has_audio AND NOT f.is_disc AND `+cond+` LIMIT 5000`, args...)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			serverError(w, r, err)
			return
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ids": ids})
}
