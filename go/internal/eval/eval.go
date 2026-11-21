// eval.go — port of src/eval/index.ts (Evaluator): measures R@5 / R@10
// per search strategy over a dataset generated from real observations.
// Go surface: CLI `ginapse eval [project]` (TS: runEvalCLI from local.ts).
package eval

import (
	"fmt"
	"sort"
	"time"

	core "ginapse-go/internal/core"
)

// ── Types (TS names preserved, snake_case on the wire) ──

type EvalQuestion struct {
	Query      string `json:"query"`
	ExpectedID string `json:"expected_id"`
	Project    string `json:"project"`
	Difficulty string `json:"difficulty"` // easy | medium | hard
	ObsType    string `json:"obs_type"`
}

type EvalDataset struct {
	Questions   []EvalQuestion `json:"questions"`
	GeneratedAt int64          `json:"generated_at"`
	ObsCount    int            `json:"obs_count"`
	Embedder    string         `json:"embedder"`
}

type EvalResult struct {
	Strategy     string             `json:"strategy"`
	RecallAt5    float64            `json:"recall_at_5"`
	RecallAt10   float64            `json:"recall_at_10"`
	ByDifficulty map[string]float64 `json:"by_difficulty"`
	ByType       map[string]float64 `json:"by_type"`
	LatencyMs    int64              `json:"latency_ms"`
}

type EvalComparison struct {
	Winner      string             `json:"winner"`
	DeltaRecall map[string]float64 `json:"delta_recall"`
	Summary     string             `json:"summary"`
}

type EvalDatasetOpts struct {
	Limit    int64
	Embedder string
}

// SearchStrategy — TS SearchStrategy (query, project) → SearchResult[].
type SearchStrategy func(query, project string) ([]core.SearchResult, error)

// Evaluator — TS Evaluator.
type Evaluator struct{}

// GenerateDataset — TS generateDataset: query = obs title (the agent wrote
// it — it should always be findable); difficulty by age + same-type count.
func (e *Evaluator) GenerateDataset(store core.Store, opts EvalDatasetOpts) (EvalDataset, error) {
	limit := opts.Limit
	if limit == 0 {
		limit = 500
	}
	observations, err := store.GetAll("", limit)
	if err != nil {
		return EvalDataset{}, err
	}
	active := make([]core.Observation, 0, len(observations))
	for _, o := range observations {
		if o.DeletedAt == nil && o.ArchivedAt == nil {
			active = append(active, o)
		}
	}

	questions := make([]EvalQuestion, 0, len(active))
	for _, obs := range active {
		questions = append(questions, EvalQuestion{
			Query:      obs.Title,
			ExpectedID: obs.ID,
			Project:    obs.Project,
			Difficulty: classifyDifficulty(obs, active),
			ObsType:    obs.Type,
		})
	}
	return EvalDataset{
		Questions:   questions,
		GeneratedAt: time.Now().UnixMilli(),
		ObsCount:    len(active),
		Embedder:    opts.Embedder,
	}, nil
}

// Run — TS run: R@5 / R@10 per strategy, broken down by difficulty and type.
func (e *Evaluator) Run(dataset EvalDataset, strategies map[string]SearchStrategy) []EvalResult {
	results := make([]EvalResult, 0, len(strategies))

	for name, searchFn := range strategies {
		startMs := time.Now()

		hits5, hits10 := 0, 0
		byDifficulty := map[string]*hitTotal{
			"easy":   {},
			"medium": {},
			"hard":   {},
		}
		byType := map[string]*hitTotal{}

		for _, q := range dataset.Questions {
			rawResults, err := searchFn(q.Query, q.Project)
			if err != nil {
				// TS: console.error + continue
				continue
			}
			inTop5, inTop10 := false, false
			for i, r := range rawResults {
				id := r.Obs.ID
				if i < 5 && id == q.ExpectedID {
					inTop5 = true
				}
				if i < 10 && id == q.ExpectedID {
					inTop10 = true
				}
			}
			if inTop5 {
				hits5++
			}
			if inTop10 {
				hits10++
			}

			d := byDifficulty[q.Difficulty]
			if d == nil {
				d = &hitTotal{}
				byDifficulty[q.Difficulty] = d
			}
			d.total++
			if inTop5 {
				d.hits5++
			}

			t := byType[q.ObsType]
			if t == nil {
				t = &hitTotal{}
				byType[q.ObsType] = t
			}
			t.total++
			if inTop5 {
				t.hits5++
			}
		}

		total := len(dataset.Questions)
		results = append(results, EvalResult{
			Strategy:   name,
			RecallAt5:  recall(hits5, total),
			RecallAt10: recall(hits10, total),
			ByDifficulty: map[string]float64{
				"easy":   ratio(byDifficulty["easy"]),
				"medium": ratio(byDifficulty["medium"]),
				"hard":   ratio(byDifficulty["hard"]),
			},
			ByType:    typeRatios(byType),
			LatencyMs: time.Since(startMs).Milliseconds(),
		})
	}

	sort.SliceStable(results, func(i, j int) bool { return results[i].RecallAt5 > results[j].RecallAt5 })
	return results
}

func recall(hits, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(hits) / float64(total)
}

type hitTotal struct{ hits5, total int }

func ratio(v *hitTotal) float64 {
	if v == nil || v.total == 0 {
		return 0
	}
	return float64(v.hits5) / float64(v.total)
}

func typeRatios(m map[string]*hitTotal) map[string]float64 {
	out := make(map[string]float64, len(m))
	for k, v := range m {
		out[k] = ratio(v)
	}
	return out
}

// Compare — TS compare: winner by R@5, deltas vs the worst strategy, and a
// printable summary table.
func (e *Evaluator) Compare(results []EvalResult) EvalComparison {
	if len(results) == 0 {
		return EvalComparison{Winner: "none", DeltaRecall: map[string]float64{}, Summary: "No results to compare"}
	}
	sorted := make([]EvalResult, len(results))
	copy(sorted, results)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].RecallAt5 > sorted[j].RecallAt5 })

	winner := sorted[0]
	baseline := sorted[len(sorted)-1]

	delta := make(map[string]float64, len(sorted))
	for _, r := range sorted {
		delta[r.Strategy] = r.RecallAt5 - baseline.RecallAt5
	}

	lines := make([]string, 0, len(sorted))
	for _, r := range sorted {
		lines = append(lines, fmt.Sprintf("  %-25s R@5=%s  R@10=%s  %dms",
			r.Strategy, pct(r.RecallAt5), pct(r.RecallAt10), r.LatencyMs))
	}
	summary := fmt.Sprintf("Winner: %s (R@5=%s)\n\n%s", winner.Strategy, pct(winner.RecallAt5), joinLines(lines))

	return EvalComparison{Winner: winner.Strategy, DeltaRecall: delta, Summary: summary}
}

// classifyDifficulty — TS _classifyDifficulty.
func classifyDifficulty(obs core.Observation, all []core.Observation) string {
	ageDays := float64(time.Now().UnixMilli()-obs.CreatedAt) / 86_400_000

	sameTypeInProject := 0
	for _, o := range all {
		if o.Project == obs.Project && o.Type == obs.Type && o.ID != obs.ID {
			sameTypeInProject++
		}
	}
	if ageDays < 7 && sameTypeInProject < 3 {
		return "easy"
	}
	if ageDays > 30 || sameTypeInProject > 10 {
		return "hard"
	}
	return "medium"
}

func pct(n float64) string { return fmt.Sprintf("%.1f%%", n*100) }

func joinLines(lines []string) string {
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return out
}
