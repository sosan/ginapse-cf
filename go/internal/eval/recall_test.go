package eval

// recall_test.go — LoCoMo-style recall eval over the parity seed dataset.
// Go mirror of tests/eval/recall.ts: same fixed QA pairs (keep in sync),
// flat hybrid search (MemSearchFlat), accuracy@k + MRR, non-zero exit
// (t.Fatalf) below the regression threshold.
//
// Run: go test ./internal/eval/ -run TestRecall -count=1
// (or scripts/eval_recall.sh for both targets)

import (
	"path/filepath"
	"testing"

	core "ginapse-go/internal/core"
	storepkg "ginapse-go/internal/store"
	stubpkg "ginapse-go/internal/stub"
)

// recallQA — query → expected obs id (seed: tests/parity/seed.ts).
// Keep in sync with tests/eval/recall.ts QA_PAIRS.
var recallQA = []struct {
	query    string
	expected string
}{
	{"JWT signing algorithm and TTL", "obs-gin-001"},
	{"refresh token httpOnly cookie storage", "obs-gin-002"},
	{"route guard middleware chain order", "obs-gin-003"},
	{"CORS allowlist origins staging", "obs-gin-004"},
	{"upstream library leaks stack traces", "obs-gin-005"},
	{"race condition session refresh fix", "obs-gin-006"},
	{"move session storage to Redis decision", "obs-gin-007"},
	{"Redis key expiry sliding sessions", "obs-gin-008"},
	{"rate limiting at the edge", "obs-gin-009"},
	{"429 retry loop exhausted budget", "obs-gin-010"},
	{"dashboard crash after cache warmup", "obs-gin-012"},
	{"null-safe metrics collector fix", "obs-gin-013"},
	{"K8s upgrade checklist stateful sets", "obs-gin-014"},
	{"Postgres connection pool sizing", "obs-gin-015"},
	{"deprecate JSON logging OTLP", "obs-gin-016"},
	{"internal RPC keep-alive design", "obs-gin-017"},
	{"semantic dedup threshold analysis", "obs-gin-018"},
	{"retry with jitter helper", "obs-gin-019"},
	{"cookie expiry drift slow clocks", "obs-gin-023"},
	{"session cookie sameSite config", "obs-gin-025"},
}

const (
	recallProject = "ginapse-cf"
	recallK       = 10
	minAccAt5     = 0.15 // regression gate; TS baseline on seed: acc@5=0.20, acc@10=0.45, MRR≈0.209
)

func TestRecallFlat(t *testing.T) {
	st, vectors, embedder, _, err := stubpkg.SeedDataset(filepath.Join(t.TempDir(), "eval.db"), storepkg.SchemaSQL)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	c := core.NewGinapseCore(st, vectors, embedder, stubpkg.StableScheduler{})

	project := recallProject
	hits5, hits10 := 0, 0
	rrSum := 0.0
	for _, qa := range recallQA {
		res, err := c.MemSearchFlat(core.MemSearchInput{
			Query: qa.query, Project: &project, Limit: recallK, Scope: "all", Detail: "L2",
		})
		if err != nil {
			t.Fatalf("query %q: %v", qa.query, err)
		}
		rank := -1
		for i, r := range res {
			if r.ID == qa.expected {
				rank = i
				break
			}
		}
		if rank >= 0 && rank < 5 {
			hits5++
		}
		if rank >= 0 && rank < recallK {
			hits10++
		}
		if rank >= 0 {
			rrSum += 1.0 / float64(rank+1)
		} else {
			t.Logf("miss: %q (want %s)", qa.query, qa.expected)
		}
	}

	n := float64(len(recallQA))
	acc5 := float64(hits5) / n
	acc10 := float64(hits10) / n
	mrr := rrSum / n
	t.Logf("questions=%d accuracy@5=%.3f accuracy@10=%.3f mrr=%.4f", len(recallQA), acc5, acc10, mrr)
	if acc5 < minAccAt5 {
		t.Fatalf("accuracy@5 %.1f%% < %.0f%% threshold", acc5*100, minAccAt5*100)
	}
}
