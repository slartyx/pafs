package api

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// blobs: n unit vectors around each of the given centres (dim dimensions).
func blobs(rng *rand.Rand, centres [][]float32, n int, spread float32) (vecs [][]float32, group []int) {
	for g, c := range centres {
		for range n {
			v := make([]float32, len(c))
			for d := range v {
				v[d] = c[d] + spread*float32(rng.NormFloat64())
			}
			toUnit(v)
			vecs, group = append(vecs, v), append(group, g)
		}
	}
	return vecs, group
}

// Two sounds far apart become two islands: every point is nearer to the middle of its own group
// than to the other one, and a point placed later lands with its group.
func TestLayoutIslands(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 9))
	dim := 64
	centres := make([][]float32, 2)
	for g := range centres {
		centres[g] = make([]float32, dim)
		for d := range dim {
			centres[g][d] = float32(rng.NormFloat64())
		}
		toUnit(centres[g])
	}
	vecs, group := blobs(rng, centres, 150, 0.04)
	b := pcaBasis(vecs, 10)
	marks := make([][]float32, len(vecs))
	for i, v := range vecs {
		marks[i] = make([]float32, len(b.comps))
		b.project(v, marks[i])
	}
	pos := toUnitSquare(umapLayout(marks))
	var mid [2][2]float32
	for i, p := range pos {
		mid[group[i]][0] += p[0] / 150
		mid[group[i]][1] += p[1] / 150
	}
	d := func(p, q [2]float32) float64 { return math.Hypot(float64(p[0]-q[0]), float64(p[1]-q[1])) }
	for i, p := range pos {
		if p[0] < 0 || p[0] > 1 || p[1] < 0 || p[1] > 1 {
			t.Fatalf("point %d off the map: %v", i, p)
		}
		if d(p, mid[group[i]]) >= d(p, mid[1-group[i]]) {
			t.Fatalf("point %d of group %d lies with the other group", i, group[i])
		}
	}
	pl := &atlasPlacer{basis: b, marks: marks, pos: pos, centroids: centres, known: map[int64]atlasXYC{}}
	extra, _ := blobs(rng, centres[1:], 1, 0.04)
	xy, c := pl.place(-1, extra[0])
	if c != 1 || d(xy, mid[1]) >= d(xy, mid[0]) {
		t.Fatalf("placed at %v (cluster %d), groups at %v", xy, c, mid)
	}
}

// The size of the real atlas: a 3000 release sample in 40 directions.
func TestLayoutSpeed(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	rng := rand.New(rand.NewPCG(1, 1))
	centres := make([][]float32, 12)
	for g := range centres {
		centres[g] = make([]float32, 512)
		for d := range centres[g] {
			centres[g][d] = float32(rng.NormFloat64())
		}
		toUnit(centres[g])
	}
	vecs, _ := blobs(rng, centres, 250, 0.05)
	t0 := time.Now()
	b := pcaBasis(vecs, layoutDims)
	marks := make([][]float32, len(vecs))
	for i, v := range vecs {
		marks[i] = make([]float32, len(b.comps))
		b.project(v, marks[i])
	}
	t1 := time.Now()
	umapLayout(marks)
	t.Logf("pca %v, umap %v for %d releases", t1.Sub(t0).Round(time.Millisecond), time.Since(t1).Round(time.Millisecond), len(vecs))
	if time.Since(t0) > time.Minute {
		t.Fatal("layout too slow")
	}
}
