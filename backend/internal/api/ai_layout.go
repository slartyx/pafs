package api

import (
	"cmp"
	"math"
	"math/rand/v2"
	"slices"
)

// The layout of the sound map: the sample of the atlas is reduced to its main directions (PCA),
// laid out with UMAP (alike sounds close, groups as islands) and every other release is put where
// its nearest sample releases lie.

const (
	layoutDims   = 40 // main directions kept for the neighbour search
	layoutK      = 15 // neighbours per release in the UMAP graph
	placeK       = 4  // sample releases a placed release is put between
	umapEpochs   = 500
	umapNegative = 5
	// the curve of min_dist 0.1, spread 1 (umap-learn's defaults)
	umapA = 1.577
	umapB = 0.8951
)

// basis is the mean and the main directions of a set of unit vectors.
type basis struct {
	mean  []float32
	comps [][]float32 // dims x embedding dim, orthonormal
}

// pcaBasis finds the dims main directions: power iteration with deflation on the covariance.
func pcaBasis(vecs [][]float32, dims int) *basis {
	dim := len(vecs[0])
	mean := make([]float64, dim)
	for _, v := range vecs {
		for d, x := range v {
			mean[d] += float64(x)
		}
	}
	for d := range mean {
		mean[d] /= float64(len(vecs))
	}
	cov := make([][]float64, dim)
	for i := range cov {
		cov[i] = make([]float64, dim)
	}
	c := make([]float64, dim)
	for _, v := range vecs {
		for d, x := range v {
			c[d] = float64(x) - mean[d]
		}
		for i := range dim {
			ci := c[i]
			row := cov[i]
			for j := i; j < dim; j++ {
				row[j] += ci * c[j]
			}
		}
	}
	for i := range dim {
		for j := i; j < dim; j++ {
			cov[i][j] /= float64(len(vecs))
			cov[j][i] = cov[i][j]
		}
	}
	rng := rand.New(rand.NewPCG(1, 2))
	dims = min(dims, dim)
	var comps [][]float64
	next := make([]float64, dim)
	for range dims {
		w := make([]float64, dim)
		for d := range w {
			w[d] = rng.Float64() - 0.5
		}
		for range 100 {
			for i := range dim {
				s := 0.0
				for j, x := range cov[i] {
					s += x * w[j]
				}
				next[i] = s
			}
			for _, prev := range comps { // orthogonal to the directions found already
				p := 0.0
				for d := range next {
					p += next[d] * prev[d]
				}
				for d := range next {
					next[d] -= p * prev[d]
				}
			}
			n := 0.0
			for _, x := range next {
				n += x * x
			}
			if n = math.Sqrt(n); n == 0 {
				break
			}
			for d := range next {
				w[d] = next[d] / n
			}
		}
		comps = append(comps, w)
	}
	b := &basis{mean: make([]float32, dim)}
	for d, m := range mean {
		b.mean[d] = float32(m)
	}
	for _, w := range comps {
		f := make([]float32, dim)
		for d, x := range w {
			f[d] = float32(x)
		}
		b.comps = append(b.comps, f)
	}
	return b
}

// project puts a vector into the main directions (into out, len = number of directions).
func (b *basis) project(v, out []float32) {
	for k, w := range b.comps {
		s := float32(0)
		for d, x := range v {
			s += (x - b.mean[d]) * w[d]
		}
		out[k] = s
	}
}

func dist2(a, b []float32) float32 {
	s := float32(0)
	for i := range a {
		d := a[i] - b[i]
		s += d * d
	}
	return s
}

type neighbour struct {
	i int
	d float32 // squared distance
}

// nearestOf returns the k points of pts nearest to q (skipping index skip), nearest first.
func nearestOf(q []float32, pts [][]float32, k, skip int) []neighbour {
	best := make([]neighbour, 0, k+1)
	for i, p := range pts {
		if i == skip {
			continue
		}
		d := dist2(q, p)
		if len(best) == k && d >= best[k-1].d {
			continue
		}
		at, _ := slices.BinarySearchFunc(best, d, func(n neighbour, d float32) int { return cmp.Compare(n.d, d) })
		best = slices.Insert(best, at, neighbour{i, d})
		if len(best) > k {
			best = best[:k]
		}
	}
	return best
}

// umapLayout lays the points out in 2D (UMAP: a fuzzy neighbour graph, then attraction along its
// edges and repulsion from random points). init: the first two main directions; fixed seed.
func umapLayout(pts [][]float32) [][2]float32 {
	n := len(pts)
	pos := make([][2]float32, n)
	if n == 0 {
		return pos
	}
	// start: the first two main directions, scaled to 0..10
	for k := range 2 {
		lo, hi := float32(math.Inf(1)), float32(math.Inf(-1))
		for _, p := range pts {
			lo, hi = min(lo, p[k]), max(hi, p[k])
		}
		for i, p := range pts {
			pos[i][k] = 5
			if hi > lo {
				pos[i][k] = 10 * (p[k] - lo) / (hi - lo)
			}
		}
	}
	k := min(layoutK, n-1)
	if k < 2 {
		return pos
	}
	// the fuzzy graph: each point's distances relative to its nearest neighbour, scaled so that
	// the memberships of its k neighbours add up to log2(k)
	type edge struct {
		a, b int
		w    float32
	}
	weights := map[[2]int]float32{}
	target := math.Log2(float64(k))
	for i, p := range pts {
		nn := nearestOf(p, pts, k, i)
		ds := make([]float64, len(nn))
		for j, x := range nn {
			ds[j] = math.Sqrt(float64(x.d))
		}
		rho := ds[0]
		lo, hi, sigma := 0.0, math.Inf(1), 1.0
		for range 64 {
			s := 0.0
			for _, d := range ds {
				s += math.Exp(-math.Max(0, d-rho) / sigma)
			}
			if math.Abs(s-target) < 1e-5 {
				break
			}
			if s > target {
				hi = sigma
				sigma = (lo + hi) / 2
			} else {
				lo = sigma
				if math.IsInf(hi, 1) {
					sigma *= 2
				} else {
					sigma = (lo + hi) / 2
				}
			}
		}
		for j, x := range nn {
			w := float32(math.Exp(-math.Max(0, ds[j]-rho) / sigma))
			key := [2]int{min(i, x.i), max(i, x.i)}
			if old, ok := weights[key]; ok {
				weights[key] = old + w - old*w // fuzzy union of both directions
			} else {
				weights[key] = w
			}
		}
	}
	edges := make([]edge, 0, len(weights))
	maxW := float32(0)
	for key, w := range weights {
		edges = append(edges, edge{key[0], key[1], w})
		maxW = max(maxW, w)
	}
	slices.SortFunc(edges, func(x, y edge) int { return cmp.Or(cmp.Compare(x.a, y.a), cmp.Compare(x.b, y.b)) }) // map order is random
	per := make([]float32, 0, len(edges))
	kept := edges[:0]
	for _, e := range edges {
		if e.w < maxW/umapEpochs {
			continue // would never be sampled
		}
		kept = append(kept, e)
		per = append(per, maxW/e.w)
	}
	edges = kept
	nextSample := slices.Clone(per)
	negPer := make([]float32, len(per))
	nextNeg := make([]float32, len(per))
	for i, p := range per {
		negPer[i] = p / umapNegative
		nextNeg[i] = negPer[i]
	}
	clip := func(x float32) float32 { return max(-4, min(4, x)) }
	rng := rand.New(rand.NewPCG(3, 5))
	for epoch := range umapEpochs {
		alpha := 1 - float32(epoch)/umapEpochs
		ep := float32(epoch)
		for i, e := range edges {
			if nextSample[i] > ep {
				continue
			}
			cur, oth := &pos[e.a], &pos[e.b]
			dx, dy := cur[0]-oth[0], cur[1]-oth[1]
			d2 := float64(dx*dx + dy*dy)
			if d2 > 0 {
				g := float32(-2 * umapA * umapB * math.Pow(d2, umapB-1) / (umapA*math.Pow(d2, umapB) + 1))
				gx, gy := clip(g*dx)*alpha, clip(g*dy)*alpha
				cur[0] += gx
				cur[1] += gy
				oth[0] -= gx
				oth[1] -= gy
			}
			nextSample[i] += per[i]
			negs := int((ep - nextNeg[i]) / negPer[i])
			for range max(0, negs) {
				r := rng.IntN(n)
				if r == e.a {
					continue
				}
				o := pos[r]
				dx, dy := cur[0]-o[0], cur[1]-o[1]
				d2 := float64(dx*dx + dy*dy)
				gx, gy := float32(4), float32(4)
				if d2 > 0 {
					g := float32(2 * umapB / ((0.001 + d2) * (umapA*math.Pow(d2, umapB) + 1)))
					gx, gy = clip(g*dx), clip(g*dy)
				}
				cur[0] += gx * alpha
				cur[1] += gy * alpha
			}
			nextNeg[i] += float32(max(0, negs)) * negPer[i]
		}
	}
	return pos
}
