// Tests for internal/decision — heuristic tasks, Jev guardrails, happy path.
package decision_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"ginapse-go/internal/decision"
)

func TestHeuristicTasks(t *testing.T) {
	h := decision.HeuristicDecisionEngine{}

	// classify_intent
	d, err := h.Decide(decision.Input{Task: decision.TaskClassifyIntent, Query: "how do I configure WAL"})
	if err != nil || d.Label != "search" || d.Confidence <= 0 {
		t.Fatalf("classify_intent = %+v err=%v", d, err)
	}
	d, _ = h.Decide(decision.Input{Task: decision.TaskClassifyIntent, Query: "remember this note"})
	if d.Label != "save" {
		t.Fatalf("save intent = %q", d.Label)
	}

	// rank_candidates
	d, err = h.Decide(decision.Input{
		Task:  decision.TaskRankCandidates,
		Query: "sqlite WAL checkpoint",
		Candidates: []decision.Candidate{
			{ID: "a", Text: "unrelated content about cooking"},
			{ID: "b", Text: "sqlite WAL mode checkpoint tuning notes"},
		},
	})
	if err != nil || d.Label != "b" || d.Scores["b"] <= d.Scores["a"] {
		t.Fatalf("rank = %+v", d)
	}

	// detect_relation
	d, _ = h.Decide(decision.Input{Task: decision.TaskDetectRelation, Query: "this contradicts the earlier claim"})
	if d.Label != "contradicts" {
		t.Fatalf("detect_relation = %q", d.Label)
	}
	d, _ = h.Decide(decision.Input{Task: decision.TaskDetectRelation, Query: "we chose X because it is faster"})
	if d.Label != "rationale_for" {
		t.Fatalf("rationale = %q", d.Label)
	}

	// dedup
	d, _ = h.Decide(decision.Input{
		Task:  decision.TaskDedup,
		Query: "the quick brown fox jumps over the lazy dog",
		Candidates: []decision.Candidate{
			{ID: "dup", Text: "the quick brown fox jumps over the lazy dog"},
			{ID: "other", Text: "completely different text about databases"},
		},
	})
	if d.Label != "duplicate" || d.Scores["dup"] < 0.99 {
		t.Fatalf("dedup = %+v", d)
	}
	d, _ = h.Decide(decision.Input{Task: decision.TaskDedup, Query: "short query", Candidates: []decision.Candidate{{ID: "x", Text: "unrelated words here"}}})
	if d.Label != "distinct" {
		t.Fatalf("dedup distinct = %q", d.Label)
	}

	// classify_ingest
	d, _ = h.Decide(decision.Input{Task: decision.TaskClassifyIngest, Query: "Decision: use WAL mode"})
	if d.Label != "decision/public" {
		t.Fatalf("ingest = %q", d.Label)
	}
	d, _ = h.Decide(decision.Input{Task: decision.TaskClassifyIngest, Query: "api key <secret>abc</secret> leaked"})
	if d.Label != "discovery/redacted" {
		t.Fatalf("ingest redacted = %q", d.Label)
	}

	// unknown task
	if _, err := h.Decide(decision.Input{Task: "nope"}); err == nil {
		t.Fatal("expected error for unknown task")
	}
}

func TestJevGuardrailRejectsSessionAndRedacted(t *testing.T) {
	var calls int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	j := &decision.JevDecisionEngine{URL: srv.URL, APIKey: "k"}
	for _, priv := range []string{"session", "redacted"} {
		_, err := j.Decide(decision.Input{
			Task:  decision.TaskRankCandidates,
			Query: "q",
			Candidates: []decision.Candidate{
				{ID: "ok", Text: "public text", Privacy: "public"},
				{ID: "bad", Text: "sensitive", Privacy: priv},
			},
		})
		if err == nil {
			t.Fatalf("guardrail: expected rejection for privacy %q", priv)
		}
	}
	if atomic.LoadInt64(&calls) != 0 {
		t.Fatalf("guardrail violated: %d HTTP calls made with sensitive candidates", calls)
	}
}

func TestJevHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/decide" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("missing bearer auth")
		}
		var in decision.Input
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Errorf("decode: %v", err)
		}
		if in.Task != decision.TaskClassifyIntent {
			t.Errorf("task = %q", in.Task)
		}
		_ = json.NewEncoder(w).Encode(decision.Decision{
			Task: in.Task, Label: "search", Confidence: 0.93,
			Scores: map[string]float64{"search": 0.93}, Rationale: "jev",
		})
	}))
	defer srv.Close()

	j := &decision.JevDecisionEngine{URL: srv.URL, APIKey: "k"}
	d, err := j.Decide(decision.Input{Task: decision.TaskClassifyIntent, Query: "find wal docs"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Label != "search" || d.Confidence != 0.93 || d.Engine != "jev" {
		t.Fatalf("jev decision = %+v", d)
	}
}

func TestNewFromEnvDefault(t *testing.T) {
	// Default (unset) must be the local heuristic — guardrail 2.
	e := decision.NewFromEnv()
	if e.Name() != "heuristic" {
		t.Fatalf("default engine = %q, want heuristic", e.Name())
	}
}
