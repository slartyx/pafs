package api

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// What somebody listens to, by its sound: where it stands on the mood axes, the tastes in it (a
// few groups of alike releases) and for each taste releases that sound like it and were not
// played yet. Everybody sees the own profile, admins those of all users.

const listeningMin = 5 // analysed releases played, before it says anything

type taste struct {
	Share    int            `json:"share"` // % of the plays
	Moods    []int          `json:"moods,omitempty"`
	Genres   []Count        `json:"genres"`
	Releases []atlasRelease `json:"releases"` // the most typical ones played (the own profile only)
	Tips     []atlasRelease `json:"tips"`     // not played yet
}

type listening struct {
	User     string     `json:"user"`
	Plays    int        `json:"plays"`    // of music
	Analysed int        `json:"analysed"` // of releases on the map
	Releases int        `json:"releases"` // different ones on the map
	Since    *time.Time `json:"since"`
	Enough   bool       `json:"enough"`
	Moods    []int      `json:"moods,omitempty"` // as moodAxes; 50: like the collection
	Genres   []Count    `json:"genres"`
	Tastes   []taste    `json:"tastes"`
	IDs      []int64    `json:"ids"` // the releases played, for the map (the own profile only)
}

// aiListening (GET /api/ai/listening, ?user= for admins)
func (s *Server) aiListening(w http.ResponseWriter, r *http.Request) {
	me := currentUser(r)
	id, name := me.ID, me.Username
	if q := r.URL.Query().Get("user"); q != "" {
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil {
			fail(w, http.StatusBadRequest, "invalid user")
			return
		}
		if n != me.ID {
			if !me.IsAdmin {
				fail(w, http.StatusForbidden, "admin only")
				return
			}
			if err := s.pool.QueryRow(r.Context(), `SELECT coalesce((SELECT username FROM users WHERE id = $1), '')`, n).Scan(&name); err != nil {
				serverError(w, r, err)
				return
			}
			if name == "" {
				fail(w, http.StatusNotFound, "no such user")
				return
			}
			id = n
		}
	}
	out, err := s.listeningOf(r.Context(), id, id == me.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	out.User = name
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listeningOf(ctx context.Context, user int64, own bool) (*listening, error) {
	out := &listening{Genres: []Count{}, Tastes: []taste{}, IDs: []int64{}}
	st := s.sounds()
	rows, err := s.pool.Query(ctx, `
		SELECT coalesce(p.id, f.id), count(*), min(pl.played_at) FROM plays pl JOIN tracks t ON t.id = pl.track_id
		JOIN folders f ON f.id = t.folder_id LEFT JOIN folders p ON f.is_disc AND p.id = f.parent_id
		WHERE pl.user_id = $1 AND `+musicOnly+` GROUP BY 1 ORDER BY 1`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	played := map[int64]bool{}
	var of []int32
	var weights []float64
	for rows.Next() {
		var id int64
		var n int
		var first time.Time
		if err := rows.Scan(&id, &n, &first); err != nil {
			return nil, err
		}
		played[id] = true
		out.Plays += n
		if out.Since == nil || first.Before(*out.Since) {
			out.Since = &first
		}
		if st == nil {
			continue
		}
		if i, ok := st.index[id]; ok {
			out.Analysed += n
			of = append(of, i)
			weights = append(weights, math.Sqrt(float64(n))) // one album on repeat is not the whole taste
			if own {
				out.IDs = append(out.IDs, id)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out.Releases = len(of)
	if len(of) < listeningMin {
		return out, nil
	}
	out.Enough = true
	out.Moods = st.meanMood(of, weights)
	genres := func(of []int32) []Count {
		n := map[string]int{}
		for _, i := range of {
			if g := st.genres[st.genre[i]]; g != "" {
				n[g]++
			}
		}
		return topCounts(n, 6)
	}
	out.Genres = genres(of)

	vecs := make([][]float32, len(of))
	total := 0.0
	for j, i := range of {
		vecs[j] = st.at(int(i))
		total += weights[j]
	}
	assign, cents := kmeans(vecs, min(5, max(1, len(of)/20)), 25)
	var ids []int64
	type group struct {
		taste
		typical, tips []int64
	}
	var groups []group
	taken := map[int64]bool{}
	for c, cent := range cents {
		var g group
		var in []int32
		var w []float64
		sum := 0.0
		for j, a := range assign {
			if a == c {
				in, w = append(in, of[j]), append(w, weights[j])
				sum += weights[j]
			}
		}
		if len(in) == 0 {
			continue
		}
		g.Share, g.Moods, g.Genres = int(100*sum/total+0.5), st.meanMood(in, w), genres(in)[:min(3, len(genres(in)))]
		g.Releases, g.Tips = []atlasRelease{}, []atlasRelease{}
		if own {
			slices.SortFunc(in, func(x, y int32) int { return cmp.Compare(dot(st.at(int(y)), cent), dot(st.at(int(x)), cent)) })
			for _, i := range in[:min(3, len(in))] {
				g.typical = append(g.typical, st.ids[i])
			}
		}
		g.tips = st.unheard(cent, played, taken, 8)
		ids = append(append(ids, g.typical...), g.tips...)
		groups = append(groups, g)
	}
	names, err := s.releaseNames(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		for _, id := range g.typical {
			if x, ok := names[id]; ok {
				g.Releases = append(g.Releases, x)
			}
		}
		for _, id := range g.tips {
			if x, ok := names[id]; ok {
				g.Tips = append(g.Tips, x)
			}
		}
		out.Tastes = append(out.Tastes, g.taste)
	}
	slices.SortStableFunc(out.Tastes, func(x, y taste) int { return cmp.Compare(y.Share, x.Share) })
	return out, nil
}

// unheard: the n releases nearest to a sound that were not played, one per artist and label.
func (st *soundStore) unheard(v []float32, played, taken map[int64]bool, n int) []int64 {
	type hit struct {
		i int
		s float32
	}
	hits := make([]hit, len(st.ids))
	parallel(len(st.ids), func(from, to int) {
		for i := from; i < to; i++ {
			hits[i] = hit{i, dot(v, st.at(i))}
		}
	})
	slices.SortFunc(hits, func(a, b hit) int { return cmp.Compare(b.s, a.s) })
	var out []int64
	artists, labels := map[int64]bool{}, map[int64]bool{}
	for _, h := range hits {
		id, artist, label := st.ids[h.i], st.artist[h.i], st.label[h.i]
		if played[id] || taken[id] || (artist != 0 && artists[artist]) || (label != 0 && labels[label]) {
			continue
		}
		taken[id], artists[artist], labels[label] = true, true, true
		if out = append(out, id); len(out) == n {
			break
		}
	}
	return out
}

// aiListeners (GET /api/ai/listeners, admins): who has played music, the most first.
func (s *Server) aiListeners(w http.ResponseWriter, r *http.Request) {
	type listener struct {
		ID    int64     `json:"id"`
		Name  string    `json:"name"`
		Plays int       `json:"plays"`
		Last  time.Time `json:"last"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT u.id, u.username, count(*), max(pl.played_at) FROM plays pl JOIN users u ON u.id = pl.user_id
		JOIN tracks t ON t.id = pl.track_id JOIN folders f ON f.id = t.folder_id WHERE `+musicOnly+`
		GROUP BY u.id ORDER BY 3 DESC, 1`)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	out := []listener{}
	for rows.Next() {
		var x listener
		if err := rows.Scan(&x.ID, &x.Name, &x.Plays, &x.Last); err != nil {
			serverError(w, r, err)
			return
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
