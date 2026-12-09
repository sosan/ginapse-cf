package core_test

import (
	"fmt"
	"testing"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

// seedBench — N observaciones en un proyecto, tipos variados.
func seedBench(b *testing.B, st *store.Store, n int) {
	b.Helper()
	now := int64(1700000000000)
	types := []core.ObsType{"bugfix", "architecture", "decision", "pattern", "config", "discovery", "learning", "rationale"}
	for i := range n {
		t := types[i%len(types)]
		content := fmt.Sprintf("observación %d sobre auth token refresh y sesión %d", i, i%50)
		if _, err := st.Save(core.Observation{
			ID: fmt.Sprintf("b%d", i), Title: fmt.Sprintf("titulo %d", i), Type: t,
			Content: content, Project: "bench", Scope: "project", Privacy: "local",
			ContentHash: core.HashObservation(fmt.Sprintf("titulo %d", i), t, content, "project"),
			Strength:    1, CreatedAt: now + int64(i), UpdatedAt: now + int64(i),
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func benchCore(b *testing.B, n int) (*core.GinapseCore, *store.Store) {
	b.Helper()
	st, err := store.Open(b.TempDir()+"/bench.db", store.SchemaSQL)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })
	seedBench(b, st, n)
	return core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{}), st
}

func BenchmarkStoreSearchFTS(b *testing.B) {
	c, st := benchCore(b, 2000)
	_ = c
	b.ResetTimer()
	for b.Loop() {
		if _, err := st.Search("auth token", core.SearchOpts{Project: new("bench"), Limit: 10}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStoreSearchAll(b *testing.B) {
	_, st := benchCore(b, 2000)
	b.ResetTimer()
	for b.Loop() {
		if _, err := st.Search("*", core.SearchOpts{Project: new("bench"), Limit: 20}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMemSearchFlat(b *testing.B) {
	c, _ := benchCore(b, 2000)
	p := "bench"
	b.ResetTimer()
	for b.Loop() {
		if _, err := c.MemSearchFlat(core.MemSearchInput{Query: "auth token", Project: &p, Limit: 10}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHybridV4(b *testing.B) {
	c, st := benchCore(b, 2000)
	p := "bench"
	in := core.HybridV4Input{
		Query: "auth token", Project: &p, Limit: 10,
		Store: st, Vectors: c.Vectors(), Now: func() int64 { return 1700000000000 },
	}
	b.ResetTimer()
	for b.Loop() {
		if _, err := core.HybridV4(in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRunDecayJob(b *testing.B) {
	c, _ := benchCore(b, 2000)
	b.ResetTimer()
	for b.Loop() {
		if _, err := c.RunDecayJob(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMemSave(b *testing.B) {
	c, _ := benchCore(b, 100)
	b.ResetTimer()
	i := 0
	for b.Loop() {
		if _, err := c.MemSave(core.MemSaveInput{
			Title: fmt.Sprintf("bench save %d", i), Type: "discovery",
			Content: fmt.Sprintf("contenido bench %d", i), Project: "bench", Scope: "project",
		}); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

func BenchmarkEvaluateRetrieval(b *testing.B) {
	c, _ := benchCore(b, 500)
	p := "bench"
	cases := []core.EvalCase{
		{Query: "auth token", ExpectedIDs: []string{"b0", "b8"}, Project: &p},
		{Query: "sesión", ExpectedIDs: []string{"b1"}, Project: &p},
	}
	b.ResetTimer()
	for b.Loop() {
		if _, err := c.EvaluateRetrieval(cases, 10); err != nil {
			b.Fatal(err)
		}
	}
}
