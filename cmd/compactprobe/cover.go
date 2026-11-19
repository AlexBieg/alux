package main

import (
	"fmt"
	"sort"
	"strings"
)

// coverFloor is the centered cosine a newer sentence needs to join a covering set; unrelated sentences sit near 0.
const coverFloor = 0.15

// coverThresholds are coverage shares (in hundredths) at or above which a sentence counts as already said;
// at k=1 coverage is cosine squared, so 16 matches the centered 0.40 view.
var coverThresholds = []int{12, 16, 20, 25, 30}

func init() {
	for k := 1; k <= 3; k++ {
		for _, t := range coverThresholds {
			k, thr := k, float32(t)/100
			name := fmt.Sprintf("tightcov%d_%d", k, t)
			registry[name] = func(s *session) (string, error) {
				vecs, err := sessionVectors(s)
				if err != nil {
					return "", err
				}
				j := &coverJudge{vecs: centered(vecs), k: k, thr: thr}
				return reverseMMRJudged(s.steps, s.cut, true, j, func(st []step, cut int, reply func([]step, int, int) string) string {
					return collapse(st, cut, false, true, true, reply)
				}), nil
			}
			viewNames = append(viewNames, name)
		}
	}
}

// coverJudge drops a sentence when a non-negative combination of at most k newer sentences explains at least
// thr of its direction.
type coverJudge struct {
	vecs map[string][]float32
	k    int
	thr  float32
	seen [][]float32
}

func (c *coverJudge) see(text string) {
	for _, u := range units(text) {
		if v := c.vecs[u]; v != nil {
			c.seen = append(c.seen, v)
		}
	}
}

func (c *coverJudge) novel(s string) bool {
	v := c.vecs[strings.TrimSpace(s)]
	if v == nil {
		return true
	}
	return coverage(v, c.seen, c.k) < c.thr
}

func dot(a, b []float32) float32 {
	var d float32
	for i := range a {
		d += a[i] * b[i]
	}
	return d
}

// coverage is the largest squared norm of v's projection onto the span of a subset of its k nearest vectors in
// seen, counting only subsets whose least-squares weights are all positive.
func coverage(v []float32, seen [][]float32, k int) float32 {
	type cand struct {
		u   []float32
		cos float32
	}
	var near []cand
	for _, u := range seen {
		if d := dot(v, u); d > coverFloor {
			near = append(near, cand{u, d})
		}
	}
	sort.Slice(near, func(a, b int) bool { return near[a].cos > near[b].cos })
	if len(near) > k {
		near = near[:k]
	}
	best := float32(0)
	for mask := 1; mask < 1<<len(near); mask++ {
		var us [][]float32
		var b []float64
		for i := range near {
			if mask&(1<<i) != 0 {
				us = append(us, near[i].u)
				b = append(b, float64(near[i].cos))
			}
		}
		g := make([][]float64, len(us))
		for i := range us {
			g[i] = make([]float64, len(us))
			for j := range us {
				g[i][j] = float64(dot(us[i], us[j]))
			}
		}
		w, ok := solve(g, b)
		if !ok {
			continue
		}
		cov := 0.0
		for i := range w {
			if w[i] <= 0 {
				ok = false
			}
			cov += w[i] * b[i]
		}
		if ok && float32(cov) > best {
			best = float32(cov)
		}
	}
	return best
}

// solve returns x with g x = b by Gaussian elimination with partial pivoting, or false when g is near singular.
func solve(g [][]float64, b []float64) ([]float64, bool) {
	n := len(b)
	a := make([][]float64, n)
	for i := range a {
		a[i] = append(append([]float64(nil), g[i]...), b[i])
	}
	for col := 0; col < n; col++ {
		p := col
		for r := col + 1; r < n; r++ {
			if abs(a[r][col]) > abs(a[p][col]) {
				p = r
			}
		}
		if abs(a[p][col]) < 1e-6 {
			return nil, false
		}
		a[col], a[p] = a[p], a[col]
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := a[r][col] / a[col][col]
			for c := col; c <= n; c++ {
				a[r][c] -= f * a[col][c]
			}
		}
	}
	x := make([]float64, n)
	for i := range x {
		x[i] = a[i][n] / a[i][i]
	}
	return x, true
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
