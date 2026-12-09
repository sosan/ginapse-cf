// Test de rerank post-RRF en HybridV4: el cross-encoder (stub) reordena el
// top-N en Go y marca "rerank" en Sources.
package core_test

import (
	"fmt"
	"path/filepath"
	"testing"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

type lenReranker struct{ calls int }

func (r *lenReranker) Rerank(_ string, docs []core.RerankDoc) ([]float64, error) {
	r.calls++
	out := make([]float64, len(docs))
	for i, d := range docs {
		out[i] = float64(len(d.Text))
	}
	return out, nil
}

func TestHybridV4Rerank(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"), store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatal(err)
	}
	sv := stub.NewStubVectorStore()
	now := func() int64 { return 1_700_000_000_000 }
	for i := 0; i < 6; i++ {
		content := "corto"
		if i%2 == 0 {
			content = "contenido muy largo que el reranker stub puntúa alto porque puntúa por longitud de texto"
		}
		obs := core.Observation{
			ID: fmt.Sprintf("obs-%d", i), Title: fmt.Sprintf("titulo %d", i),
			Type: "learning", Content: content, Project: "p", Scope: "project", Privacy: "local",
			Strength: 1, CreatedAt: now(), UpdatedAt: now(),
		}
		if _, err := st.Save(obs); err != nil {
			t.Fatal(err)
		}
		if err := sv.Insert(obs.ID, core.EmbeddingMap{Drawer: []float64{1, 0, 0}}); err != nil {
			t.Fatal(err)
		}
	}
	emb := []float64{1, 0, 0}
	p := "p"
	base, err := core.HybridV4(core.HybridV4Input{
		Query: "titulo", QueryEmbedding: emb, Project: &p,
		Store: st, Vectors: sv, Limit: 6, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	rr := &lenReranker{}
	got, err := core.HybridV4(core.HybridV4Input{
		Query: "titulo", QueryEmbedding: emb, Project: &p,
		Store: st, Vectors: sv, Limit: 6, Now: now,
		Reranker: rr, RerankTopN: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rr.calls != 1 {
		t.Fatalf("rerank calls = %d, want 1", rr.calls)
	}
	if len(got) != len(base) {
		t.Fatalf("len = %d, want %d", len(got), len(base))
	}
	// score = longitud del texto → los pares (contenido largo) primero
	for i := 0; i < 3; i++ {
		if want := fmt.Sprintf("obs-%d", i*2); got[i].Obs.ID != want {
			t.Fatalf("top[%d] = %s, want %s", i, got[i].Obs.ID, want)
		}
	}
	found := false
	for _, src := range got[0].Sources {
		if src == "rerank" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Sources de top[0] sin 'rerank': %v", got[0].Sources)
	}
}
