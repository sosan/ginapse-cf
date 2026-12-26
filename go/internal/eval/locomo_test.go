package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

func TestRunLoCoMoSynthetic(t *testing.T) {
	// Dataset sintético mínimo: 1 muestra, 2 sesiones × 2 turnos, 2 QA.
	raw := []map[string]any{{
		"sample_id": "conv-x",
		"conversation": map[string]any{
			"session_1": []map[string]any{
				{"speaker": "A", "dia_id": "D1:1", "text": "Caroline went to the LGBTQ support group on 7 May 2023"},
				{"speaker": "B", "dia_id": "D1:2", "text": "Mel replied hey"},
			},
			"session_2": []map[string]any{
				{"speaker": "A", "dia_id": "D2:1", "text": "They also visited the museum"},
			},
		},
		"qa": []map[string]any{
			{"question": "When did Caroline go to the support group?", "answer": "7 May 2023", "evidence": []string{"D1:1"}, "category": 2},
			{"question": "No evidence question", "answer": 42, "evidence": []string{"D"}, "category": 1},
		},
	}}
	path := filepath.Join(t.TempDir(), "locomo.json")
	b, _ := json.Marshal(raw)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	samples, err := LoadLoCoMo(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) != 1 || len(samples[0].QA) != 2 {
		t.Fatalf("load: %d samples", len(samples))
	}
	st, err := store.Open(t.TempDir()+"/t.db", store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	c := core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{})
	rep, err := RunLoCoMo(c, samples, 200, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Ingested != 3 {
		t.Fatalf("ingested = %d, want 3", rep.Ingested)
	}
	if rep.N != 1 { // solo la QA con evidence válido ("D" suelto se descarta)
		t.Fatalf("n = %d, want 1", rep.N)
	}
	for name, v := range map[string]float64{"r1": rep.R1, "r50": rep.R50, "r200": rep.R200, "mrr": rep.MRR, "p50": rep.P50} {
		if v < 0 || v > 1 {
			t.Fatalf("%s = %f fuera de [0,1]", name, v)
		}
	}
	// el turno D1:1 existe vía topic_key (el core asigna el ID)
	if _, ok, err := st.FindByTopicKey("session_1/D1:1", "locomo-conv-x", "project"); err != nil || !ok {
		t.Fatalf("falta obs session_1/D1:1 (ok=%v err=%v)", ok, err)
	}
}

func TestRunLoCoMoExcludeAdversarial(t *testing.T) {
	// Categoría 5 = adversarial_answer: Engram la excluye (N=1536 = cats 1-4).
	raw := []map[string]any{{
		"sample_id": "conv-adv",
		"conversation": map[string]any{
			"session_1": []map[string]any{
				{"speaker": "A", "dia_id": "D1:1", "text": "Caroline visited the museum on Monday"},
			},
		},
		"qa": []map[string]any{
			{"question": "When did Caroline visit the museum?", "answer": "Monday", "evidence": []string{"D1:1"}, "category": 2},
			{"question": "What did Caroline realize?", "adversarial_answer": "No answer", "evidence": []string{"D1:1"}, "category": 5},
		},
	}}
	path := filepath.Join(t.TempDir(), "locomo-adv.json")
	b, _ := json.Marshal(raw)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	samples, err := LoadLoCoMo(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir()+"/t.db", store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	c := core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{})
	repAll, err := RunLoCoMo(c, samples, 200, false, false)
	if err != nil {
		t.Fatal(err)
	}
	repAligned, err := RunLoCoMo(c, samples, 200, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if repAll.N != 2 || repAligned.N != 1 {
		t.Fatalf("N all=%d aligned=%d, want 2, 1", repAll.N, repAligned.N)
	}
}

func TestScoreLoCoMoCasesDeduplicatesEpisodeExpansion(t *testing.T) {
	// Un episodio en el puesto 0 expande sus turnos, repitiendo el mismo ID
	// de evidencia muchas veces dentro del top-50. Sin deduplicar, R@50
	// y P@50 se inflan por encima de 1.
	cases := []core.CaseResult{{
		ExpectedIDs:  []string{"ev-1"},
		RetrievedIDs: []string{"ep-1", "ev-1", "ev-1", "ev-1", "other"},
		RecallAtK:    1,
		MRR:          0.5, // ev-1 en posición 2 del ranking deduplicado del core
	}}
	r1, r50, r200, mrr, p50 := scoreLoCoMoCases(cases)
	if r1 != 0 || r50 != 1 || r200 != 1 || mrr != 0.5 {
		t.Fatalf("r1=%v r50=%v r200=%v mrr=%v, want 0,1,1,0.5", r1, r50, r200, mrr)
	}
	if want := 1.0 / 3; p50 != want { // 1 hit / 3 IDs únicos ("ep-1", "ev-1", "other")
		t.Fatalf("p50=%v, want %v", p50, want)
	}
}
