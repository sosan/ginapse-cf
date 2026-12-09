package core_test

import (
	"testing"
	"time"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

// Fase 12 — EvaluateRetrieval: Recall@k / Precision@k / MRR sobre mem_search.
func TestEvaluateRetrieval(t *testing.T) {
	st, err := store.Open(t.TempDir()+"/test.db", store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatal(err)
	}
	c := core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{})
	now := time.Now().UnixMilli()
	save := func(id, title, content string) {
		if _, err := st.Save(core.Observation{
			ID: id, Title: title, Type: "discovery", Content: content,
			Project: "demo", Scope: "project", Privacy: "local",
			ContentHash: "h" + id, Strength: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("e1", "oauth login flow", "login via oauth2 code flow")
	save("e2", "db index tuning", "btree index on user_id")
	save("e3", "session cookie flags", "cookie httponly samesite")

	res, err := c.EvaluateRetrieval([]core.EvalCase{
		{Query: "oauth login", ExpectedIDs: []string{"e1"}},
		{Query: "index", ExpectedIDs: []string{"e2", "e1"}}, // e1 no relevante → recall 0.5
		{Query: "nothing matches this zzz", ExpectedIDs: []string{"e3"}},
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.NumCases != 3 || len(res.Cases) != 3 {
		t.Fatalf("cases=%d", res.NumCases)
	}
	// caso 1: e1 debe aparecer → recall 1
	if res.Cases[0].RecallAtK != 1 {
		t.Fatalf("caso1 recall=%v retrieved=%v", res.Cases[0].RecallAtK, res.Cases[0].RetrievedIDs)
	}
	// caso 2: recall 0.5 (solo e2 de 2 esperados)
	if res.Cases[1].RecallAtK != 0.5 {
		t.Fatalf("caso2 recall=%v retrieved=%v", res.Cases[1].RecallAtK, res.Cases[1].RetrievedIDs)
	}
	// caso 3: nada relevante → recall 0, missing e3
	if res.Cases[2].RecallAtK != 0 || len(res.Cases[2].Missing) != 1 {
		t.Fatalf("caso3 recall=%v missing=%v", res.Cases[2].RecallAtK, res.Cases[2].Missing)
	}
	// agregados en [0,1]
	if res.RecallAtK < 0 || res.RecallAtK > 1 || res.MRR < 0 || res.MRR > 1 {
		t.Fatalf("agregados fuera de rango: %+v", res)
	}
}
