package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"ginapse-go/internal/decision"
	embedderpkg "ginapse-go/internal/embedder"
)

// TestDecisionCacheEndToEnd — GINAPSE_DECISIONS=jev against a fake /v1/decide
// server + GINAPSE_LLM_CACHE=hash: the second identical Decide must be served
// from the cache (server called once).
func TestDecisionCacheEndToEnd(t *testing.T) {
	var calls int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/decide" {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt64(&calls, 1)
		var in decision.Input
		_ = json.NewDecoder(r.Body).Decode(&in)
		_ = json.NewEncoder(w).Encode(decision.Decision{
			Task: in.Task, Label: "learning", Confidence: 0.91, Engine: "jev",
		})
	}))
	defer srv.Close()

	t.Setenv("GINAPSE_DECISIONS", "jev")
	t.Setenv("GINAPSE_JEV_URL", srv.URL)
	t.Setenv("GINAPSE_LLM_CACHE", "hash")
	t.Setenv("GINAPSE_LLM_CACHE_PATH", filepath.Join(t.TempDir(), "llm_cache.json"))

	eng := buildDecisionEngine(embedderpkg.NewHash())
	if eng.Name() != "jev" {
		t.Fatalf("engine name = %q", eng.Name())
	}
	in := decision.Input{
		Task:       decision.TaskClassifyIngest,
		Query:      "how do I configure the cache",
		Candidates: []decision.Candidate{{ID: "c1", Text: "cache config docs", Privacy: "public"}},
	}
	d1, err := eng.Decide(in)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := eng.Decide(in)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("server calls = %d, want 1 (second Decide must hit cache)", calls)
	}
	if d2.Engine != "jev+cache" || d2.Label != d1.Label || d2.Confidence != d1.Confidence {
		t.Fatalf("cached decision mismatch: %+v vs %+v", d2, d1)
	}

	// Cache off → every call hits the server.
	t.Setenv("GINAPSE_LLM_CACHE", "off")
	t.Setenv("GINAPSE_LLM_CACHE_PATH", filepath.Join(t.TempDir(), "off.json"))
	engOff := buildDecisionEngine(embedderpkg.NewHash())
	if _, err := engOff.Decide(in); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("cache off: server calls = %d, want 2", calls)
	}
}

// TestGenericHTTPEngine — GINAPSE_DECISIONS=http with a custom path.
func TestGenericHTTPEngine(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var in decision.Input
		_ = json.NewDecoder(r.Body).Decode(&in)
		_ = json.NewEncoder(w).Encode(decision.Decision{Task: in.Task, Label: "x", Engine: "http"})
	}))
	defer srv.Close()

	t.Setenv("GINAPSE_DECISIONS", "http")
	t.Setenv("GINAPSE_DECIDE_URL", srv.URL)
	t.Setenv("GINAPSE_DECIDE_PATH", "/custom/decide")
	t.Setenv("GINAPSE_LLM_CACHE", "off")

	eng := buildDecisionEngine(embedderpkg.NewHash())
	if eng.Name() != "http" {
		t.Fatalf("name = %q, want http", eng.Name())
	}
	if _, err := eng.Decide(decision.Input{Task: decision.TaskDedup, Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/custom/decide" {
		t.Fatalf("path = %q, want /custom/decide", gotPath)
	}
}
