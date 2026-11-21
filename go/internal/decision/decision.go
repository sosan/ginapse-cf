// decision.go — Fase 7: IDecisionEngine (Go-only, post-parity).
//
// Typed decisions with probabilities: classify / score / route. Two
// adapters:
//
//   - HeuristicDecisionEngine (default, local, deterministic) — keyword /
//     Jaccard rules; never leaves the binary.
//   - JevDecisionEngine (opt-in cloud, GINAPSE_DECISIONS=jev) — TypeSafe AI
//     HTTP endpoint. Early access: never on the critical path.
//
// Hard guardrails (not optional):
//  1. Observations with privacy `session` or `redacted` are NEVER sent
//     outside the binary — the Jev adapter rejects the whole call.
//  2. Default is always the local heuristic; Jev only via explicit env.
//  3. Jev stays opt-in (explicit `decide` surface) until it measurably beats
//     the heuristic on R@k/P@k (see plan Fase 7 exit).
package decision

import (
	"fmt"
	"sort"
	"strings"
)

// Task — decision task kinds (the 5 integration points from the plan).
type Task string

const (
	TaskClassifyIntent Task = "classify_intent" // 1. intent classification
	TaskRankCandidates Task = "rank_candidates" // 2. hybrid re-ranking
	TaskDetectRelation Task = "detect_relation" // 3. mem_related edges
	TaskDedup          Task = "dedup"           // 4. consolidation / merge
	TaskClassifyIngest Task = "classify_ingest" // 5. type/privacy at mem_save
)

// Candidate — one option the engine scores/routes over.
type Candidate struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	Privacy string `json:"privacy,omitempty"`
}

// Input — one decision request.
type Input struct {
	Task       Task              `json:"task"`
	Query      string            `json:"query"`
	Candidates []Candidate       `json:"candidates,omitempty"`
	Context    map[string]string `json:"context,omitempty"`
}

// Decision — typed outcome with probabilities.
type Decision struct {
	Task       Task               `json:"task"`
	Label      string             `json:"label"`
	Confidence float64            `json:"confidence"`
	Scores     map[string]float64 `json:"scores"` // candidate id → score
	Rationale  string             `json:"rationale"`
	Engine     string             `json:"engine"`
}

// Engine — IDecisionEngine.
type Engine interface {
	Name() string
	Decide(in Input) (Decision, error)
}

// ── HeuristicDecisionEngine (default, local) ──────────────

// HeuristicDecisionEngine — deterministic keyword/Jaccard rules.
type HeuristicDecisionEngine struct{}

func (HeuristicDecisionEngine) Name() string { return "heuristic" }

// Decide — route by task.
func (h HeuristicDecisionEngine) Decide(in Input) (Decision, error) {
	switch in.Task {
	case TaskClassifyIntent:
		return h.classifyIntent(in), nil
	case TaskRankCandidates:
		return h.rankCandidates(in), nil
	case TaskDetectRelation:
		return h.detectRelation(in), nil
	case TaskDedup:
		return h.dedup(in), nil
	case TaskClassifyIngest:
		return h.classifyIngest(in), nil
	default:
		return Decision{}, fmt.Errorf("unknown decision task %q", in.Task)
	}
}

// tokenize — lowercase word tokens.
func tokenize(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(strings.ToLower(s)) {
		w = strings.Trim(w, ".,;:!?()[]{}\"'")
		if w != "" {
			out[w] = true
		}
	}
	return out
}

// jaccard — set overlap ratio.
func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for w := range a {
		if b[w] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	return float64(inter) / float64(union)
}

// keywordScore — fraction of query tokens present in text.
func keywordScore(query, text string) float64 {
	q := tokenize(query)
	if len(q) == 0 {
		return 0
	}
	t := tokenize(text)
	hit := 0
	for w := range q {
		if t[w] {
			hit++
		}
	}
	return float64(hit) / float64(len(q))
}

// classifyIntent — label = intent whose keywords best match the query.
func (h HeuristicDecisionEngine) classifyIntent(in Input) Decision {
	rules := map[string][]string{
		"search":   {"find", "buscar", "search", "lookup", "qué", "que", "how", "cómo"},
		"save":     {"save", "guardar", "remember", "record", "anotar"},
		"update":   {"update", "actualizar", "change", "cambiar"},
		"delete":   {"delete", "borrar", "remove", "eliminar"},
		"stats":    {"stats", "estadísticas", "cuántos", "how many"},
		"navigate": {"why", "topics", "missing", "evolved", "unsure", "rationale"},
	}
	best, bestScore := "general", 0.0
	scores := map[string]float64{}
	for label, kws := range rules {
		s := 0.0
		for _, kw := range kws {
			if strings.Contains(strings.ToLower(in.Query), kw) {
				s += 1.0 / float64(len(kws))
			}
		}
		scores[label] = s
		if s > bestScore {
			best, bestScore = label, s
		}
	}
	return Decision{
		Task: in.Task, Label: best, Confidence: bestScore,
		Scores: scores, Engine: h.Name(),
		Rationale: fmt.Sprintf("keyword match on query %q", in.Query),
	}
}

// rankCandidates — score each candidate by keyword overlap + Jaccard with the
// query; label = top candidate.
func (h HeuristicDecisionEngine) rankCandidates(in Input) Decision {
	scores := map[string]float64{}
	best, bestScore := "", 0.0
	for _, c := range in.Candidates {
		s := 0.7*keywordScore(in.Query, c.Text) + 0.3*jaccard(tokenize(in.Query), tokenize(c.Text))
		scores[c.ID] = s
		if s > bestScore {
			best, bestScore = c.ID, s
		}
	}
	return Decision{
		Task: in.Task, Label: best, Confidence: bestScore, Scores: scores,
		Engine: h.Name(), Rationale: "0.7*keyword + 0.3*jaccard vs query",
	}
}

// detectRelation — keyword rules over query+candidate text.
func (h HeuristicDecisionEngine) detectRelation(in Input) Decision {
	text := strings.ToLower(in.Query + " " + candidateText(in))
	rules := []struct {
		label string
		kws   []string
	}{
		{"contradicts", []string{"contradict", "contradice", "conflict", "opuesto"}},
		{"supersedes", []string{"supersede", "reemplaza", "replaces", "obsoleto"}},
		{"rationale_for", []string{"because", "porque", "ya que", "since", "rationale", "razón"}},
		{"caused_by", []string{"caused", "causó", "due to", "por culpa de"}},
		{"related", []string{"related", "relacionado", "similar", "parecido", "parte de", "part of"}},
	}
	best, bestScore := "related", 0.0
	scores := map[string]float64{}
	for _, r := range rules {
		s := 0.0
		for _, kw := range r.kws {
			if strings.Contains(text, kw) {
				s += 1.0 / float64(len(r.kws))
			}
		}
		scores[r.label] = s
		if s > bestScore {
			best, bestScore = r.label, s
		}
	}
	return Decision{
		Task: in.Task, Label: best, Confidence: bestScore, Scores: scores,
		Engine: h.Name(), Rationale: "keyword rules over query+candidate text",
	}
}

// dedup — label "duplicate" when max Jaccard vs any candidate ≥ 0.8.
func (h HeuristicDecisionEngine) dedup(in Input) Decision {
	q := tokenize(in.Query)
	best, bestScore := "", 0.0
	scores := map[string]float64{}
	for _, c := range in.Candidates {
		s := jaccard(q, tokenize(c.Text))
		scores[c.ID] = s
		if s > bestScore {
			best, bestScore = c.ID, s
		}
	}
	label := "distinct"
	if bestScore >= 0.8 {
		label = "duplicate"
	}
	return Decision{
		Task: in.Task, Label: label, Confidence: bestScore, Scores: scores,
		Engine: h.Name(), Rationale: fmt.Sprintf("max jaccard %.2f vs %q (threshold 0.8)", bestScore, best),
	}
}

// classifyIngest — type + privacy from raw text (mirrors MemoryExtractor /
// StripPrivate semantics at ingest time).
func (h HeuristicDecisionEngine) classifyIngest(in Input) Decision {
	text := in.Query
	lower := strings.ToLower(text)
	typ := "discovery"
	for _, p := range []struct {
		prefix string
		typ    string
	}{
		{"decision:", "decision"}, {"learning:", "learning"}, {"pattern:", "pattern"},
		{"bugfix:", "bugfix"}, {"architecture:", "architecture"}, {"config:", "config"},
		{"rationale:", "rationale"},
	} {
		if strings.HasPrefix(lower, p.prefix) {
			typ = p.typ
			break
		}
	}
	privacy := "public"
	if strings.Contains(lower, "<private>") || strings.Contains(lower, "<secret>") || strings.Contains(lower, "<token>") {
		privacy = "redacted"
	}
	scores := map[string]float64{"type:" + typ: 1.0, "privacy:" + privacy: 1.0}
	return Decision{
		Task: in.Task, Label: typ + "/" + privacy, Confidence: 1.0,
		Scores: scores, Engine: h.Name(),
		Rationale: "prefix rules + private-tag scan",
	}
}

func candidateText(in Input) string {
	var sb strings.Builder
	for _, c := range in.Candidates {
		sb.WriteString(c.Text)
		sb.WriteString(" ")
	}
	return sb.String()
}

// SortedScores — helper for consumers: scores sorted desc by value.
func SortedScores(d Decision) []string {
	type kv struct {
		k string
		v float64
	}
	pairs := make([]kv, 0, len(d.Scores))
	for k, v := range d.Scores {
		pairs = append(pairs, kv{k, v})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].v > pairs[j].v })
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, p.k)
	}
	return out
}
