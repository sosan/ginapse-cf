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
	rep, err := RunLoCoMo(c, samples, 200, false)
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
