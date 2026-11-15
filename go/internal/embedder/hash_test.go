package embedder

import (
	"testing"

	core "ginapse-go/internal/core"
)

// Hash embedder contract: deterministic, 256d, unit-ish norm not required
// (CosineSim normalizes). Used as the offline fallback everywhere.
func TestHashEmbedder(t *testing.T) {
	h := NewHash()
	obs := &core.Observation{Title: "auth design", Type: "decision", Content: "rotate cookies"}
	m1, err := h.Embed(obs)
	if err != nil {
		t.Fatal(err)
	}
	m2, _ := h.Embed(obs)
	if m1.Root == nil || len(m1.Root) != DefaultDims {
		t.Fatalf("Root dims = %d, want %d", len(m1.Root), DefaultDims)
	}
	for _, v := range []struct {
		name string
		a, b []float64
	}{
		{"Root", m1.Root, m2.Root},
		{"Wing", m1.Wing, m2.Wing},
		{"Room", m1.Room, m2.Room},
		{"Drawer", m1.Drawer, m2.Drawer},
	} {
		for i := range v.a {
			if v.a[i] != v.b[i] {
				t.Fatalf("%s not deterministic at %d", v.name, i)
			}
		}
	}
	if h.ModelID() != "hash/offline" || h.Dims() != int64(DefaultDims) {
		t.Fatalf("ModelID/Dims = %s/%d", h.ModelID(), h.Dims())
	}
	q, err := h.EmbedQuery("some query", nil)
	if err != nil || len(q) != DefaultDims {
		t.Fatalf("EmbedQuery: %v len=%d", err, len(q))
	}
}
