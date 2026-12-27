package api

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"

	"plainaudiofs/internal/embed"
)

// A sound journey: from one release to another in small steps. The way is the straight line
// between the two sound vectors; at each step the track nearest to that point of the line (of a
// release not on the way yet) is the next stop. Both ends play their most typical track.

type journeyStop struct {
	atlasPoint
	Track  int64 `json:"track"`
	Placed bool  `json:"placed"` // x, y and c are on the map of the atlas (it was computed)
}

type journey struct {
	Tracks []Track       `json:"tracks"`
	Stops  []journeyStop `json:"stops"`
}

// aiJourney (POST /api/ai/journey {from, to, steps}): steps 3..40 stops, both ends included.
func (s *Server) aiJourney(w http.ResponseWriter, r *http.Request) {
	if s.aiOff(w) {
		return
	}
	var req struct {
		From  int64 `json:"from"`
		To    int64 `json:"to"`
		Steps int   `json:"steps"`
	}
	if err := readJSON(r, &req); err != nil || req.From == req.To || req.From <= 0 || req.To <= 0 {
		fail(w, http.StatusBadRequest, "expected {from, to, steps} with two different releases")
		return
	}
	if req.Steps == 0 {
		req.Steps = 12
	}
	if req.Steps < 3 || req.Steps > 40 {
		fail(w, http.StatusBadRequest, "steps: 3 to 40")
		return
	}
	ctx := r.Context()
	ends, err := s.releaseVectors(ctx, []int64{req.From, req.To})
	if err != nil {
		serverError(w, r, err)
		return
	}
	var a, b *atlasRelease
	for i := range ends {
		switch ends[i].ID {
		case req.From:
			a = &ends[i]
		case req.To:
			b = &ends[i]
		}
	}
	if a == nil || b == nil {
		fail(w, http.StatusConflict, "both releases need sound vectors (not analysed yet)")
		return
	}

	n := req.Steps
	rels := make([]int64, 0, n)
	tracks := make([]int64, 0, n)
	used := map[int64]bool{a.ID: true, b.ID: true}
	first, err := s.typicalTrack(ctx, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	rels, tracks = append(rels, a.ID), append(tracks, first)
	for i := 1; i < n-1; i++ {
		t := float32(i) / float32(n-1)
		v := make([]float32, len(a.vec))
		for d := range v {
			v[d] = (1-t)*a.vec[d] + t*b.vec[d]
		}
		toUnit(v)
		hits, err := s.nearest(ctx, embed.Literal(v), 120)
		if err != nil {
			serverError(w, r, err)
			return
		}
		for _, h := range hits {
			if !used[h.release] {
				used[h.release] = true
				rels, tracks = append(rels, h.release), append(tracks, h.track)
				break
			}
		}
	}
	last, err := s.typicalTrack(ctx, b)
	if err != nil {
		serverError(w, r, err)
		return
	}
	rels, tracks = append(rels, b.ID), append(tracks, last)

	out := journey{Tracks: []Track{}, Stops: []journeyStop{}}
	list, err := s.queryTracks(ctx, `WHERE t.id = ANY($1)`, tracks)
	if err != nil {
		serverError(w, r, err)
		return
	}
	byID := map[int64]Track{}
	for _, t := range list {
		byID[t.ID] = t
	}
	for _, id := range tracks {
		if t, ok := byID[id]; ok {
			out.Tracks = append(out.Tracks, t)
		}
	}
	stops, err := s.releaseVectors(ctx, rels)
	if err != nil {
		serverError(w, r, err)
		return
	}
	pl := s.placer()
	for i, id := range rels {
		j := slices.IndexFunc(stops, func(x atlasRelease) bool { return x.ID == id })
		if j < 0 {
			continue
		}
		st := journeyStop{atlasPoint: stops[j].point([2]float32{}, 0), Track: tracks[i]}
		if pl != nil {
			xy, c := pl.place(stops[j].ID, stops[j].vec)
			st.atlasPoint, st.Placed = stops[j].point(xy, c), true
		}
		out.Stops = append(out.Stops, st)
	}
	writeJSON(w, http.StatusOK, out)
}

// typicalTrack: the track of a release that sounds most like the whole release.
func (s *Server) typicalTrack(ctx context.Context, x *atlasRelease) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		SELECT t.id FROM folders f JOIN tracks t ON t.folder_id = f.id JOIN emb_clap e ON e.track_id = t.id
		WHERE f.id = $1 OR (f.is_disc AND f.parent_id = $1)
		ORDER BY e.v <=> $2::vector, t.id LIMIT 1`, x.ID, embed.Literal(x.vec)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errors.New("release without analysed tracks")
	}
	return id, err
}
