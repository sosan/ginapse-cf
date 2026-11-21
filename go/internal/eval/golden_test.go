// Golden eval — real strategies (fts5 / semantic / hybrid_v4) over a seeded
// store with the deterministic hash embedder + SQLiteVec. Guards the
// retrieval-quality floor of the Go port.
package eval_test

import (
	"fmt"
	"path/filepath"
	"testing"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/embedder"
	"ginapse-go/internal/eval"
	"ginapse-go/internal/store"
	"ginapse-go/internal/vector"
)

func TestGoldenEvalRealStrategies(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "golden.db")
	st, err := store.Open(dbPath, store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatal(err)
	}
	sv, err := vector.OpenSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sv.Close()

	emb := embedder.NewHash()
	now := int64(1_700_000_000_000)
	topics := []string{"sqlite WAL mode", "FTS5 tokenizer", "PageRank damping", "Ebbinghaus decay", "HNSW layer levels"}
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("obs-%02d", i)
		title := fmt.Sprintf("%s — note %d", topics[i%len(topics)], i)
		obs := core.Observation{
			ID: id, Title: title, Type: core.ObsDiscovery, Content: "content about " + title,
			Scope: "project", Project: "golden", SessionID: "s",
			Privacy: "public", ContentHash: id, Strength: 1.0,
			LastAccessed: now, CreatedAt: now, UpdatedAt: now,
		}
		if _, err := st.Save(obs); err != nil {
			t.Fatal(err)
		}
		em, err := emb.Embed(&obs)
		if err != nil {
			t.Fatal(err)
		}
		if err := sv.Insert(id, em); err != nil {
			t.Fatal(err)
		}
	}

	strategies := map[string]eval.SearchStrategy{
		"fts5_only": func(query, proj string) ([]core.SearchResult, error) {
			p := proj
			return st.Search(query, core.SearchOpts{Project: &p, Limit: 10})
		},
		"semantic": func(query, _ string) ([]core.SearchResult, error) {
			e, err := emb.EmbedQuery(query, nil)
			if err != nil {
				return nil, err
			}
			m, err := sv.Query(e, "drawer", 10, 0, false)
			if err != nil {
				return nil, err
			}
			out := make([]core.SearchResult, 0, len(m))
			for _, mm := range m {
				out = append(out, core.SearchResult{Obs: core.Observation{ID: mm.ID}, Score: mm.Score, Sources: []string{"semantic"}})
			}
			return out, nil
		},
		"hybrid_v4": func(query, proj string) ([]core.SearchResult, error) {
			e, err := emb.EmbedQuery(query, nil)
			if err != nil {
				return nil, err
			}
			p := proj
			res, err := core.HybridV4(core.HybridV4Input{
				Query: query, QueryEmbedding: e, Project: &p,
				Store: st, Vectors: sv, Limit: 10,
				Now: func() int64 { return now },
			})
			if err != nil {
				return nil, err
			}
			out := make([]core.SearchResult, 0, len(res))
			for _, r := range res {
				out = append(out, core.SearchResult{Obs: r.Obs, Score: r.Score, Sources: r.Sources})
			}
			return out, nil
		},
	}

	ev := &eval.Evaluator{}
	ds, err := ev.GenerateDataset(st, eval.EvalDatasetOpts{Embedder: emb.ModelID()})
	if err != nil {
		t.Fatal(err)
	}
	// Only the golden project.
	filtered := ds.Questions[:0]
	for _, q := range ds.Questions {
		if q.Project == "golden" {
			filtered = append(filtered, q)
		}
	}
	ds.Questions = filtered
	if len(ds.Questions) != 20 {
		t.Fatalf("questions = %d, want 20", len(ds.Questions))
	}

	results := ev.Run(ds, strategies)
	cmp := ev.Compare(results)
	t.Logf("\n%s", cmp.Summary)

	byName := map[string]eval.EvalResult{}
	for _, r := range results {
		byName[r.Strategy] = r
		if r.RecallAt5 < 0 || r.RecallAt5 > 1 || r.RecallAt10 < r.RecallAt5 {
			t.Fatalf("%s out of range: %+v", r.Strategy, r)
		}
	}
	// Title queries against a deterministic embedder: hybrid must find at
	// least 80% at R@5 (golden floor).
	if byName["hybrid_v4"].RecallAt5 < 0.8 {
		t.Fatalf("hybrid_v4 R@5 = %.2f, golden floor 0.8", byName["hybrid_v4"].RecallAt5)
	}
	if cmp.Winner == "none" {
		t.Fatal("no winner")
	}
}
