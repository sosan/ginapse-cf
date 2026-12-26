// Package core — port of src/core/hybrid/index.ts (hybridV4, RRF fusion).
package core

import (
	"os"
	"sort"
	"strconv"
)

const rrfK = 60.0

type HybridV4Input struct {
	Query          string
	QueryEmbedding []float64
	Project        *string
	Store          Store
	Vectors        Vectors
	Now            func() int64
	Limit          int
	// Metadata filters (Fase 12) — applied at the store level.
	Room     *string
	Agent    *string
	TopicKey *string
	// Reranker opcional: reordena el top-N tras el RRF (en Go, no en CH).
	Reranker   Reranker
	RerankTopN int // 0 → 50
}

type ScoredResult struct {
	Obs     Observation
	Score   float64
	Sources []string
}

// HybridV4 — 5 signals fused with Reciprocal Rank Fusion.
func HybridV4(input HybridV4Input) ([]ScoredResult, error) {
	query := input.Query
	queryEmbedding := input.QueryEmbedding
	project := input.Project
	limit := input.Limit

	// Los topK por señal escalan con el limit pedido: con limit alto (eval,
	// k=200) los 20/20/30 fijos topeaban el recall en ~70 candidatos.
	candLimit := limit
	if candLimit < 20 {
		candLimit = 20
	}
	var err error
	// Lexical signal: prefer real BM25 when the store implements LexicalRanker.
	// BM25 scores are max-normalized to (0,1] and scaled to one RRF slot so the
	// ftsW weight stays on the same scale as the rank-based fallback.
	bm25Active := false
	bm25Scores := map[string]float64{}
	var bm25Results []SearchResult
	if lr, ok := input.Store.(LexicalRanker); ok && project != nil {
		res, err := lr.RankBM25(*project, query, candLimit)
		if err != nil {
			return nil, err // no silent fallback to FTS on BM25 errors
		}
		maxSc := 0.0
		for _, r := range res {
			if r.Score > maxSc {
				maxSc = r.Score
			}
		}
		if maxSc > 0 {
			for _, r := range res {
				bm25Scores[r.Obs.ID] = r.Score / maxSc
			}
		}
		bm25Active = true
		bm25Results = res
	}
	var ftsResults []SearchResult
	if !bm25Active {
		ftsResults, err = input.Store.Search(query, SearchOpts{
			Project: project, Limit: candLimit, IncludeArchived: false,
			Room: input.Room, Agent: input.Agent, TopicKey: input.TopicKey,
		})
		if err != nil {
			return nil, err
		}
	}

	semanticMatches := []VectorMatch{}
	// Semántica multi-nivel: drawer+room+root (wing = project+type+scope,
	// sin señal para queries; probado y empeora R@50 87.4%→79.0%).
	levelScores := map[string]float64{}
	for _, level := range []string{"drawer", "room", "root"} {
		matches, err := input.Vectors.Query(queryEmbedding, level, candLimit, 0, false)
		if err != nil {
			return nil, err
		}
		for i, m := range matches {
			levelScores[m.ID] += 1 / (rrfK + float64(i+1))
		}
		semanticMatches = append(semanticMatches, matches...)
	}
	lvlPairs := make([]scorePair, 0, len(levelScores))
	for id, sc := range levelScores {
		lvlPairs = append(lvlPairs, scorePair{id: id, score: sc})
	}
	sort.SliceStable(lvlPairs, func(i, j int) bool { return lvlPairs[i].score > lvlPairs[j].score })
	semanticRank := map[string]int{}
	for i, p := range lvlPairs {
		semanticRank[p.id] = i + 1
	}

	var preferences []PreferencePattern
	if project != nil {
		preferences, err = input.Store.GetPreferences(*project, input.Now()-30*86400000)
		if err != nil {
			return nil, err
		}
	}

	// ── Signal 3: temporal proximity ─────────────────────────────────
	temporalScores := newOrderedScores() // JS Map — insertion order preserved
	if len(semanticMatches) > 0 {
		anchor, ok, err := input.Store.GetByID(semanticMatches[0].ID)
		if err != nil {
			return nil, err
		}
		if ok {
			nearby, err := input.Store.Search("*", SearchOpts{
				Project: project,
				Limit:   max(30, limit/2),
				Since:   anchor.CreatedAt - 7*86400000,
				Room:    input.Room, Agent: input.Agent, TopicKey: input.TopicKey,
			})
			if err != nil {
				return nil, err
			}
			for _, r := range nearby {
				daysDiff := abs(float64(r.Obs.CreatedAt-anchor.CreatedAt)) / 86400000.0
				temporalScores.set(r.Obs.ID, 1/(1+daysDiff))
			}
		}
	}

	// ── Build preference boost map ────────────────────────────────────
	preferenceBoost := map[string]float64{}
	maxAccess := 1.0
	for _, p := range preferences {
		if float64(p.AccessCount) > maxAccess {
			maxAccess = float64(p.AccessCount)
		}
	}
	for _, p := range preferences {
		preferenceBoost[p.ObsType+"/"+p.TopicFamily] = float64(p.AccessCount) / maxAccess
	}

	// ── Collect all candidate IDs ─────────────────────────────────────
	allIDs := []string{}
	seenIDs := map[string]bool{}
	addID := func(id string) {
		if !seenIDs[id] {
			seenIDs[id] = true
			allIDs = append(allIDs, id)
		}
	}
	for _, r := range ftsResults {
		addID(r.Obs.ID)
	}
	for _, r := range bm25Results {
		addID(r.Obs.ID)
	}
	for _, m := range semanticMatches {
		addID(m.ID)
	}
	for _, id := range temporalScores.ids() {
		addID(id)
	}

	// ── Load all candidates ───────────────────────────────────────────
	obsMap := map[string]Observation{}
	for _, r := range ftsResults {
		obsMap[r.Obs.ID] = r.Obs
	}
	var missing []string
	for _, id := range allIDs {
		if _, ok := obsMap[id]; !ok {
			missing = append(missing, id)
		}
	}
	for _, id := range missing {
		obs, ok, err := input.Store.GetByID(id)
		if err != nil {
			return nil, err
		}
		if ok && obs.DeletedAt == nil && obs.ArchivedAt == nil {
			obsMap[id] = obs
		}
	}

	// ── Build rank maps (1-indexed) ────────────────────────────────────
	ftsRank := map[string]int{}
	if !bm25Active {
		for i, r := range ftsResults {
			ftsRank[r.Obs.ID] = i + 1
		}
	}
	// semanticRank ya construido arriba (fusión multi-nivel drawer+room+root)
	// temporal: sort by score desc (TS [...map.entries()].sort — stable,
	// entries iterate insertion order)
	pairs := temporalScores.entries()
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].score > pairs[j].score })
	temporalRank := map[string]int{}
	for i, p := range pairs {
		temporalRank[p.id] = i + 1
	}

	// ── RRF fusion with decay weight ──────────────────────────────────
	// GINAPSE_W_FTS overrides the lexical weight in both paths (BM25 and FTS).
	// 0.45 = default validado en LoCoMo (samples=3, N=494: R@50 0.8422 vs
	// 0.8270 con 0.30, MRR 0.4700 vs 0.4261). 0 desactiva la señal léxica.
	ftsW := 0.45
	if v := os.Getenv("GINAPSE_W_FTS"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			ftsW = f
		}
	}
	scored := []ScoredResult{}
	for _, id := range allIDs {
		obs, ok := obsMap[id]
		if !ok {
			continue
		}

		ftsSc := 0.0
		if bm25Active {
			// BM25 max-normalized to (0,1]; scale to the same RRF range a
			// rank-1 FTS hit would get, so w_fts keeps one meaning.
			ftsSc = bm25Scores[id] / (rrfK + 1)
		} else if rank, ok := ftsRank[id]; ok {
			ftsSc = 1.0 / (rrfK + float64(rank))
		}
		semanticSc := 0.0
		if rank, ok := semanticRank[id]; ok {
			semanticSc = 1 / (rrfK + float64(rank))
		}
		temporalSc := 0.0
		if rank, ok := temporalRank[id]; ok {
			temporalSc = 1 / (rrfK + float64(rank))
		}

		prefKey := obs.Type + `/` + optString(obs.Room)
		prefBoost := preferenceBoost[prefKey] * 0.05
		decayBoost := obs.Strength * 0.1
		centralityBoost := 0.0 * 0.10 // probado: baja R@50 87.4%→85.2% en CI

		score := ftsSc*ftsW +
			semanticSc*0.35 +
			temporalSc*0.20 +
			prefBoost +
			decayBoost +
			centralityBoost

		var sources []string
		if ftsSc > 0 {
			sources = append(sources, "fts5")
		}
		if semanticSc > 0 {
			sources = append(sources, "semantic")
		}
		if temporalSc > 0 {
			sources = append(sources, "temporal")
		}
		if prefBoost > 0 {
			sources = append(sources, "preference")
		}
		if centralityBoost > 0 {
			sources = append(sources, "centrality")
		}

		scored = append(scored, ScoredResult{Obs: obs, Score: score, Sources: sources})
	}

	sort.SliceStable(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
	if len(scored) > limit {
		scored = scored[:limit]
	}
	// ── Rerank (cross-encoder, en Go) sobre el top-N ────────────────
	if input.Reranker != nil && len(scored) > 0 {
		topN := input.RerankTopN
		if topN <= 0 {
			topN = 50
		}
		if topN > len(scored) {
			topN = len(scored)
		}
		head := scored[:topN]
		docs := make([]RerankDoc, len(head))
		for i, r := range head {
			docs[i] = RerankDoc{ID: r.Obs.ID, Text: r.Obs.Title + "\n" + r.Obs.Content}
		}
		scores, err := input.Reranker.Rerank(query, docs)
		if err != nil {
			return nil, err
		}
		if len(scores) == len(head) {
			reranked := make([]ScoredResult, len(head))
			copy(reranked, head)
			for i := range reranked {
				reranked[i].Score = scores[i]
				reranked[i].Sources = append(append([]string{}, reranked[i].Sources...), "rerank")
			}
			sort.SliceStable(reranked, func(i, j int) bool { return reranked[i].Score > reranked[j].Score })
			copy(scored, reranked)
		}
	}
	return scored, nil
}

func optString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// orderedScores — JS Map<string, number> (insertion-ordered iteration).
type orderedScores struct {
	index map[string]float64
	keys  []string
}

func newOrderedScores() *orderedScores {
	return &orderedScores{index: map[string]float64{}}
}

func (m *orderedScores) set(k string, v float64) {
	if _, ok := m.index[k]; !ok {
		m.keys = append(m.keys, k)
	}
	m.index[k] = v
}

func (m *orderedScores) ids() []string { return m.keys }

type scorePair struct {
	id    string
	score float64
}

func (m *orderedScores) entries() []scorePair {
	out := make([]scorePair, len(m.keys))
	for i, k := range m.keys {
		out[i] = scorePair{k, m.index[k]}
	}
	return out
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
