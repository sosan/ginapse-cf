package llmcache

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"ginapse-go/internal/core"
	"ginapse-go/internal/decision"
)

// fakeEmbedder — deterministic vectors by keyword so cosine is controllable:
// texts sharing a keyword get identical vectors (cosine 1), others orthogonal.
type fakeEmbedder struct{ dims int }

func (f *fakeEmbedder) Embed(obs *core.Observation) (core.EmbeddingMap, error) {
	v, _ := f.EmbedQuery(obs.Title+" "+obs.Content, nil)
	return core.EmbeddingMap{Root: v, Drawer: v}, nil
}
func (f *fakeEmbedder) EmbedQuery(text string, opts map[string]any) ([]float64, error) {
	v := make([]float64, f.dims)
	switch {
	case contains(text, "refund"):
		v[0] = 1
	case contains(text, "bug"):
		v[1] = 1
	default:
		v[2] = 1
	}
	return v, nil
}
func (f *fakeEmbedder) ModelID() string { return "fake" }
func (f *fakeEmbedder) Dims() int64     { return int64(f.dims) }

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

// fakeEngine — counts Decide calls.
type fakeEngine struct {
	name  string
	calls *int64
}

func (e *fakeEngine) Name() string { return e.name }
func (e *fakeEngine) Decide(in decision.Input) (decision.Decision, error) {
	atomic.AddInt64(e.calls, 1)
	return decision.Decision{Task: in.Task, Label: "ok", Confidence: 0.9, Engine: e.name}, nil
}

func testInput(query string) decision.Input {
	return decision.Input{
		Task:  decision.TaskClassifyIngest,
		Query: query,
		Candidates: []decision.Candidate{
			{ID: "c1", Text: "user asks about " + query, Privacy: "public"},
		},
	}
}

func newTestCache(t *testing.T, mode Mode, emb core.Embedder) *Cache {
	t.Helper()
	c, err := New(Config{
		Mode:       mode,
		Threshold:  0.95,
		TTL:        time.Hour,
		MaxEntries: 10,
		Path:       filepath.Join(t.TempDir(), "llm_cache.json"),
	}, emb)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestHashModeHitAndMiss(t *testing.T) {
	c := newTestCache(t, ModeHash, nil)
	var calls int64
	eng := Wrap(&fakeEngine{name: "jev", calls: &calls}, c)

	in := testInput("refund the duplicate charge")
	if _, err := eng.Decide(in); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	d, err := eng.Decide(in)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("second identical Decide hit engine again (calls=%d)", calls)
	}
	if d.Engine != "jev+cache" || d.Label != "ok" {
		t.Fatalf("cached decision = %+v", d)
	}
	// Different input → miss.
	if _, err := eng.Decide(testInput("totally different question")); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestSemanticModeSimilarHit(t *testing.T) {
	c := newTestCache(t, ModeSemantic, &fakeEmbedder{dims: 8})
	var calls int64
	eng := Wrap(&fakeEngine{name: "jev", calls: &calls}, c)

	if _, err := eng.Decide(testInput("refund request please")); err != nil {
		t.Fatal(err)
	}
	// Semantically same (shares keyword "refund" → identical vector), different wording.
	d, err := eng.Decide(testInput("please refund my payment"))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("semantic hit missed: calls=%d", calls)
	}
	if d.Engine != "jev+cache" {
		t.Fatalf("engine = %q", d.Engine)
	}
	// Orthogonal input → miss.
	if _, err := eng.Decide(testInput("how to fix a bug")); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("orthogonal input should miss: calls=%d", calls)
	}
}

func TestPrivacyGuardrailBypassesCache(t *testing.T) {
	c := newTestCache(t, ModeHash, nil)
	var calls int64
	eng := Wrap(&fakeEngine{name: "jev", calls: &calls}, c)

	in := testInput("secret")
	in.Candidates[0].Privacy = "session"
	for i := 0; i < 2; i++ {
		if _, err := eng.Decide(in); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("session-privacy input must never be cached: calls=%d", calls)
	}
}

func TestPersistenceAndExpiry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "llm_cache.json")
	cfg := Config{Mode: ModeHash, Threshold: 0.95, TTL: 50 * time.Millisecond, MaxEntries: 10, Path: path}
	c, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	var calls int64
	eng := Wrap(&fakeEngine{name: "jev", calls: &calls}, c)
	in := testInput("persist me")
	if _, err := eng.Decide(in); err != nil {
		t.Fatal(err)
	}

	// Reload from disk → still a hit.
	c2, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	eng2 := Wrap(&fakeEngine{name: "jev", calls: &calls}, c2)
	if _, err := eng2.Decide(in); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("reloaded cache should hit: calls=%d", calls)
	}

	// After TTL → miss.
	time.Sleep(60 * time.Millisecond)
	c3, _ := New(cfg, nil)
	eng3 := Wrap(&fakeEngine{name: "jev", calls: &calls}, c3)
	if _, err := eng3.Decide(in); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expired entry should miss: calls=%d", calls)
	}
}

func TestEngineNamesDoNotShareEntries(t *testing.T) {
	c := newTestCache(t, ModeHash, nil)
	var calls int64
	in := testInput("shared input")
	if _, err := Wrap(&fakeEngine{name: "jev", calls: &calls}, c).Decide(in); err != nil {
		t.Fatal(err)
	}
	if _, err := Wrap(&fakeEngine{name: "http", calls: &calls}, c).Decide(in); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("different engines must not share cache entries: calls=%d", calls)
	}
}
