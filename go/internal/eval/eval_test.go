// Tests for internal/eval — dataset generation, R@5/R@10, compare.
package eval_test

import (
	"path/filepath"
	"testing"
	"time"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/eval"
	"ginapse-go/internal/store"
)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"), store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func save(t *testing.T, st *store.Store, id, title, typ string, createdAt int64) {
	t.Helper()
	obs := core.Observation{
		ID: id, Title: title, Type: typ, Content: "content of " + title,
		Scope: "project", Project: "p", SessionID: "s",
		Privacy: "public", ContentHash: id, Strength: 1.0,
		LastAccessed: createdAt, CreatedAt: createdAt, UpdatedAt: createdAt,
	}
	if _, err := st.Save(obs); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateDatasetAndDifficulty(t *testing.T) {
	st := newStore(t)
	now := time.Now().UnixMilli()
	save(t, st, "a", "recent unique", "decision", now)         // easy
	save(t, st, "b", "old one", "decision", now-40*86_400_000) // hard (age > 30d)
	save(t, st, "c", "mid", "learning", now-10*86_400_000)     // medium

	ev := &eval.Evaluator{}
	ds, err := ev.GenerateDataset(st, eval.EvalDatasetOpts{Embedder: "test-emb"})
	if err != nil {
		t.Fatal(err)
	}
	if ds.ObsCount != 3 || len(ds.Questions) != 3 || ds.Embedder != "test-emb" {
		t.Fatalf("dataset = %+v", ds)
	}
	byID := map[string]eval.EvalQuestion{}
	for _, q := range ds.Questions {
		byID[q.ExpectedID] = q
	}
	if byID["a"].Difficulty != "easy" || byID["b"].Difficulty != "hard" || byID["c"].Difficulty != "medium" {
		t.Fatalf("difficulties = %+v", byID)
	}
	if byID["a"].Query != "recent unique" || byID["a"].ObsType != "decision" {
		t.Fatalf("question = %+v", byID["a"])
	}
}

func TestRunAndCompare(t *testing.T) {
	st := newStore(t)
	now := time.Now().UnixMilli()
	save(t, st, "a", "alpha title", "decision", now)
	save(t, st, "b", "beta title", "learning", now)
	save(t, st, "c", "gamma title", "pattern", now)

	ev := &eval.Evaluator{}
	ds, err := ev.GenerateDataset(st, eval.EvalDatasetOpts{Embedder: "test-emb"})
	if err != nil {
		t.Fatal(err)
	}

	byQuery := map[string]string{}
	for _, q := range ds.Questions {
		byQuery[q.Query] = q.ExpectedID
	}
	strategies := map[string]eval.SearchStrategy{
		"perfect": func(query, _ string) ([]core.SearchResult, error) {
			return []core.SearchResult{{Obs: core.Observation{ID: byQuery[query]}, Score: 1}}, nil
		},
		"none": func(query, _ string) ([]core.SearchResult, error) {
			return nil, nil
		},
	}
	results := ev.Run(ds, strategies)
	if len(results) != 2 {
		t.Fatalf("results = %d", len(results))
	}
	// Sorted by R@5 desc: perfect first.
	if results[0].Strategy != "perfect" || results[0].RecallAt5 != 1.0 || results[0].RecallAt10 != 1.0 {
		t.Fatalf("results[0] = %+v", results[0])
	}
	if results[1].Strategy != "none" || results[1].RecallAt5 != 0 {
		t.Fatalf("results[1] = %+v", results[1])
	}
	if results[0].ByDifficulty["easy"] != 1.0 {
		t.Fatalf("by_difficulty = %+v", results[0].ByDifficulty)
	}
	if results[0].ByType["decision"] != 1.0 || results[0].ByType["learning"] != 1.0 {
		t.Fatalf("by_type = %+v", results[0].ByType)
	}

	cmp := ev.Compare(results)
	if cmp.Winner != "perfect" {
		t.Fatalf("winner = %q", cmp.Winner)
	}
	if cmp.DeltaRecall["perfect"] != 1.0 || cmp.DeltaRecall["none"] != 0 {
		t.Fatalf("delta = %+v", cmp.DeltaRecall)
	}
	if cmp.Summary == "" {
		t.Fatal("empty summary")
	}

	// Empty results edge.
	cmpEmpty := ev.Compare(nil)
	if cmpEmpty.Winner != "none" {
		t.Fatalf("empty winner = %q", cmpEmpty.Winner)
	}
}
