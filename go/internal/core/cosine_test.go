package core

import "testing"

// Regression: CosineSim indexed b[i] past the end when lengths differed
// (Ollama 768d vectors mixed with the offline fallback 256d) → panic.
// TS degrades to a NaN score; Go returns 0 ("no similarity") and must not
// crash the MCP server.
func TestCosineSimDimMismatch(t *testing.T) {
	a := []float64{1, 2, 3}
	b := []float64{1, 2}
	if got := CosineSim(a, b); got != 0 {
		t.Fatalf("mismatched dims: got %v, want 0", got)
	}
	if got := CosineSim(b, a); got != 0 {
		t.Fatalf("mismatched dims (reversed): got %v, want 0", got)
	}
	if got := CosineSim(a, a); got <= 0.99 {
		t.Fatalf("identical vectors: got %v", got)
	}
}
