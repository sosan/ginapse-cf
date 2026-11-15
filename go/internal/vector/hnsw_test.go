package vector

import (
	"math/rand"
	"sort"
	"testing"
)

func randUnitVec(rng *rand.Rand, dims int) []float32 {
	v := make([]float32, dims)
	for i := range v {
		v[i] = float32(rng.NormFloat64()) * 1000 // wide range: stresses precision
	}
	return v
}

// bruteTopK — exact ground truth by full scan (cosine distance).
func bruteTopK(vecs map[string][]float32, q []float32, k int, probe *HNSW) []cand {
	out := make([]cand, 0, len(vecs))
	for id, v := range vecs {
		out = append(out, cand{id: id, dist: probe.dist(q, v)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].dist < out[j].dist })
	if len(out) > k {
		out = out[:k]
	}
	return out
}

// TestHNSWRecall — approximate top-10 must overlap heavily with exact top-10
// (recall@10 ≥ 0.9 over 2000 vectors, a scale this system actually sees).
func TestHNSWRecall(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	dims := 384
	h := NewHNSW(dims)
	vecs := map[string][]float32{}

	const n = 2000
	for i := 0; i < n; i++ {
		id := "v" + string(rune('A'+i/100)) + string(rune('a'+i%100)) + string(rune('0'+i%10))
		_ = id
	}
	for i := 0; i < n; i++ {
		id := "v" + itoa(i)
		v := randUnitVec(rng, dims)
		vecs[id] = v
		h.Insert(id, v)
	}
	if h.Len() != n {
		t.Fatalf("Len = %d, want %d", h.Len(), n)
	}

	recallSum := 0.0
	queries := 50
	for qi := 0; qi < queries; qi++ {
		q := randUnitVec(rng, dims)
		got := h.Search(q, 10, efFor(dims, 10))
		want := bruteTopK(vecs, q, 10, h)
		set := map[string]bool{}
		for _, c := range got {
			set[c.id] = true
		}
		hit := 0
		for _, c := range want {
			if set[c.id] {
				hit++
			}
		}
		recallSum += float64(hit) / 10
	}
	recall := recallSum / float64(queries)
	if recall < 0.9 {
		t.Fatalf("recall@10 = %.3f, want ≥ 0.9", recall)
	}
	t.Logf("recall@10 = %.3f over %d vectors, %d queries", recall, n, queries)
}

// TestHNSWDelete — deleted nodes disappear from results.
func TestHNSWDelete(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	h := NewHNSW(32)
	for i := 0; i < 200; i++ {
		h.Insert("v"+itoa(i), randUnitVec(rng, 32))
	}
	target := randUnitVec(rng, 32)
	h.Insert("target", target)

	// Query near the target (its own vector): it must rank first.
	res := h.Search(target, 10, 256)
	if len(res) == 0 || res[0].id != "target" {
		t.Fatalf("target not first before delete: %+v", res[:1])
	}

	h.Delete("target")
	for _, c := range h.Search(target, 10, 256) {
		if c.id == "target" {
			t.Fatal("deleted node returned by Search")
		}
	}
	if h.Len() != 200 {
		t.Fatalf("Len after delete = %d, want 200", h.Len())
	}
}

// TestHNSWReplace — inserting an existing id replaces its vector.
func TestHNSWReplace(t *testing.T) {
	h := NewHNSW(8)
	a := make([]float32, 8)
	b := make([]float32, 8)
	b[0] = 1
	h.Insert("x", a)
	h.Insert("x", b)
	res := h.Search(b, 1, 16)
	if len(res) == 0 || res[0].id != "x" || res[0].dist > 0.01 {
		t.Fatalf("replaced vector not found: %+v", res)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	digits := []byte{}
	for i > 0 {
		digits = append([]byte{byte('0' + i%10)}, digits...)
		i /= 10
	}
	return string(digits)
}
