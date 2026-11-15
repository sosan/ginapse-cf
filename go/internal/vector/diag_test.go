package vector

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"
)

// TestDiagEF — recall vs beam width; ef→exhaustive should approach 1.0 if the
// graph is well-formed.
func TestDiagEF(t *testing.T) {
	if testing.Short() {
		t.Skip("diagnostic: slow exhaustive brute-force comparison")
	}
	rng := rand.New(rand.NewSource(42))
	run := func(dims, n int) {
		h := NewHNSW(dims)
		vecs := map[string][]float32{}
		for i := 0; i < n; i++ {
			v := make([]float32, dims)
			for j := range v {
				v[j] = float32(rng.NormFloat64())
			}
			vecs[fmt.Sprint(i)] = v
			h.Insert(fmt.Sprint(i), v)
		}
		// average out-degree at layer 0
		deg := 0
		for _, nd := range h.nodes {
			if len(nd.links) > 0 {
				deg += len(nd.links[0])
			}
		}
		t.Logf("dims=%d n=%d avgDeg0=%.1f", dims, n, float64(deg)/float64(len(h.nodes)))
		for _, ef := range []int{64, 200, 500, 1000, 2000} {
			hits := 0
			for qi := 0; qi < 20; qi++ {
				q := make([]float32, dims)
				for j := range q {
					q[j] = float32(rng.NormFloat64())
				}
				got := map[string]bool{}
				for _, c := range h.Search(q, 10, ef) {
					got[c.id] = true
				}
				type cc struct {
					id string
					d  float64
				}
				out := []cc{}
				for id, v := range vecs {
					out = append(out, cc{id, h.dist(q, v)})
				}
				sort.Slice(out, func(i, j int) bool { return out[i].d < out[j].d })
				for _, x := range out[:10] {
					if got[x.id] {
						hits++
					}
				}
			}
			t.Logf("dims=%d n=%d ef=%d recall=%.3f", dims, n, ef, float64(hits)/200)
		}
	}
	run(64, 1000)
	run(384, 2000)
}
