// Package core — port of src/core/graph-retrieval.ts.
package core

import (
	"fmt"
	"math"
	"sort"
	"time"
)

const (
	defaultBfsDepth    = 2
	defaultMinStrength = 0.2
	defaultCandidateK  = 50
	defaultTemporalWin = 24 * 60 * 60 * 1000.0
	defaultTopK        = 8
	defaultAnchorK     = 3
	defaultAnchorSimTh = 0.5
)

type GraphRetrieveOpts struct {
	Depth              int
	HasDepth           bool
	MinStrength        float64
	HasMinStrength     bool
	CandidateK         int
	AnchorK            int
	AnchorSimThreshold float64
	TemporalWindowMs   float64
	TopK               int
	HasTopK            bool
	Project            *string
	MinConfidence      *float64
	AllowedProvenance  []RelationProvenance
	ExcludeAmbiguous   *bool
}

type GraphResult struct {
	Obs             Observation
	Score           float64
	Depth           int
	Sources         []string
	RelationContext string
}

type GraphRetriever struct {
	Store    Store
	Vectors  Vectors
	Embedder Embedder
}

func (g *GraphRetriever) Retrieve(query string, opts GraphRetrieveOpts) ([]GraphResult, error) {
	depth, hasDepth := opts.Depth, opts.HasDepth
	if !hasDepth {
		depth = defaultBfsDepth
	}
	minStrength, hasMinStrength := opts.MinStrength, opts.HasMinStrength
	if !hasMinStrength {
		minStrength = defaultMinStrength
	}
	candidateK := opts.CandidateK
	if candidateK == 0 {
		candidateK = defaultCandidateK
	}
	anchorK := opts.AnchorK
	if anchorK == 0 {
		anchorK = defaultAnchorK
	}
	anchorSimThreshold := opts.AnchorSimThreshold
	if anchorSimThreshold == 0 {
		anchorSimThreshold = defaultAnchorSimTh
	}
	temporalWindowMs := opts.TemporalWindowMs
	if temporalWindowMs == 0 {
		temporalWindowMs = defaultTemporalWin
	}
	topK := opts.TopK
	if topK == 0 {
		topK = defaultTopK
	}

	// 1. Embed query and get cosine top-k anchors
	queryEmbedding, err := g.Embedder.EmbedQuery(query, map[string]any{"level": "drawer"})
	if err != nil {
		return nil, err
	}
	semanticMatches, err := g.Vectors.Query(queryEmbedding, "drawer", candidateK, 0, false)
	if err != nil {
		return nil, err
	}

	// anchors: top anchorK by similarity above threshold
	// TS: [...semanticMatches].sort((a, b) => b.score - a.score) — stable
	sortedMatches := make([]VectorMatch, len(semanticMatches))
	copy(sortedMatches, semanticMatches)
	sort.SliceStable(sortedMatches, func(i, j int) bool { return sortedMatches[i].Score > sortedMatches[j].Score })

	var anchors []Observation
	for _, m := range sortedMatches {
		if len(anchors) >= anchorK {
			break
		}
		if m.Score < anchorSimThreshold {
			break
		}
		obs, ok, err := g.Store.GetByID(m.ID)
		if err != nil {
			return nil, err
		}
		if ok && obs.DeletedAt == nil && obs.ArchivedAt == nil {
			anchors = append(anchors, obs)
		}
	}

	// 2. Graph BFS expansion from anchors
	graphCandidates, err := g.expand(anchors, depth, minStrength, expandFilterOpts{
		MinConfidence: opts.MinConfidence, AllowedProvenance: opts.AllowedProvenance,
		ExcludeAmbiguous: opts.ExcludeAmbiguous,
	})
	if err != nil {
		return nil, err
	}

	// 3. Temporal expansion from anchors
	temporalCandidates, err := g.temporalExpand(anchors, temporalWindowMs)
	if err != nil {
		return nil, err
	}

	// 4. Merge candidates (anchors + graph + temporal), deduplicate
	allCandidates := map[string]*GraphResult{}
	order := []string{}

	for i := range anchors {
		obs := anchors[i]
		allCandidates[obs.ID] = &GraphResult{Obs: obs, Score: 0, Depth: 0, Sources: []string{"semantic"}}
		order = append(order, obs.ID)
	}

	relationsByObs := map[string]Relation{}
	for _, gc := range graphCandidates {
		if _, exists := allCandidates[gc.id]; exists {
			continue
		}
		obs, ok, err := g.Store.GetByID(gc.id)
		if err != nil {
			return nil, err
		}
		if ok && obs.DeletedAt == nil && obs.ArchivedAt == nil {
			allCandidates[gc.id] = &GraphResult{Obs: obs, Score: 0, Depth: gc.depth, Sources: []string{"graph"}}
			order = append(order, gc.id)
			if gc.rel != nil {
				relationsByObs[gc.id] = *gc.rel
			}
		}
	}

	if len(relationsByObs) > 0 {
		for id, rel := range relationsByObs {
			candidate, ok := allCandidates[id]
			if !ok {
				continue
			}
			provenance := rel.Provenance
			if !rel.ProvSet {
				provenance = "INFERRED"
			}
			confidence := rel.Confidence
			if !rel.ConfSet {
				confidence = rel.Strength
			}
			candidate.RelationContext = rel.Type + " (" + provenance + ", c=" +
				toFixed2(confidence) + ", s=" + toFixed2(rel.Strength) + ")"
		}
	}

	for i := range temporalCandidates {
		obs := temporalCandidates[i]
		if existing, ok := allCandidates[obs.ID]; ok {
			existing.Sources = append(existing.Sources, "temporal")
		} else {
			allCandidates[obs.ID] = &GraphResult{Obs: obs, Score: 0, Depth: 1, Sources: []string{"temporal"}}
			order = append(order, obs.ID)
		}
	}

	// 5. Fallback to hybridV4 if graph returns too few results
	if len(allCandidates) < candidateK/2 {
		gq, err := g.Embedder.EmbedQuery(query, map[string]any{"level": "drawer"})
		if err != nil {
			return nil, err
		}
		hybridResults, err := HybridV4(HybridV4Input{
			Query: query, QueryEmbedding: gq, Project: opts.Project,
			Store: g.Store, Vectors: g.Vectors, Now: timeNowMs, Limit: candidateK,
		})
		if err != nil {
			return nil, err
		}
		for _, r := range hybridResults {
			if _, exists := allCandidates[r.Obs.ID]; !exists {
				allCandidates[r.Obs.ID] = &GraphResult{Obs: r.Obs, Score: r.Score, Depth: 0, Sources: []string{"semantic"}}
				order = append(order, r.Obs.ID)
			}
		}
	}

	// 6. Score candidates
	var candidates []*GraphResult
	for _, id := range order {
		if c, ok := allCandidates[id]; ok {
			candidates = append(candidates, c)
		}
	}
	scored, err := g.scoreCandidates(query, candidates, minStrength, hasMinStrength)
	if err != nil {
		return nil, err
	}

	// 7. Rerank (no reranker wired — graph score fallback)
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
	if len(scored) > topK {
		scored = scored[:topK]
	}
	out := make([]GraphResult, len(scored))
	for i, s := range scored {
		out[i] = *s
	}
	return out, nil
}

type expandedCandidate struct {
	id    string
	depth int
	rel   *Relation
}

type expandFilterOpts struct {
	MinConfidence     *float64
	AllowedProvenance []RelationProvenance
	ExcludeAmbiguous  *bool
}

func (g *GraphRetriever) expand(anchors []Observation, depth int, minStrength float64, opts expandFilterOpts) ([]expandedCandidate, error) {
	var results []expandedCandidate
	visited := map[string]bool{}
	type qItem struct {
		id           string
		currentDepth int
	}
	var queue []qItem
	for _, a := range anchors {
		queue = append(queue, qItem{a.ID, 0})
		visited[a.ID] = true
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.currentDepth >= depth {
			continue
		}
		relations, err := g.Store.GetRelations(cur.id)
		if err != nil {
			return nil, err
		}
		for i := range relations {
			rel := relations[i]
			provenance := rel.Provenance
			if !rel.ProvSet {
				provenance = "INFERRED"
			}
			confidence := rel.Confidence
			if !rel.ConfSet {
				confidence = rel.Strength
			}
			exclAmbig := opts.ExcludeAmbiguous == nil || *opts.ExcludeAmbiguous
			if provenance == "AMBIGUOUS" && exclAmbig {
				continue
			}
			if opts.AllowedProvenance != nil && !containsProv(opts.AllowedProvenance, provenance) {
				continue
			}
			if opts.MinConfidence != nil && confidence < *opts.MinConfidence {
				continue
			}
			if rel.Strength*confidence < minStrength {
				continue
			}
			nextID := rel.SourceID
			if rel.SourceID == cur.id {
				nextID = rel.TargetID
			}
			if visited[nextID] {
				continue
			}
			visited[nextID] = true
			rl := rel
			results = append(results, expandedCandidate{nextID, cur.currentDepth + 1, &rl})
			queue = append(queue, qItem{nextID, cur.currentDepth + 1})
		}
	}
	return results, nil
}

func (g *GraphRetriever) temporalExpand(anchors []Observation, windowMs float64) ([]Observation, error) {
	var results []Observation
	for _, anchor := range anchors {
		from := int64(float64(anchor.CreatedAt) - windowMs)
		to := int64(float64(anchor.CreatedAt) + windowMs)
		obsList, err := g.Store.GetByTimeRange(anchor.Project, from, to)
		if err != nil {
			return nil, err
		}
		for _, o := range obsList {
			if o.ID != anchor.ID {
				results = append(results, o)
			}
		}
	}
	return results, nil
}

func (g *GraphRetriever) scoreCandidates(query string, candidates []*GraphResult, minStrength float64, hasMin bool) ([]*GraphResult, error) {
	queryEmbedding, err := g.Embedder.EmbedQuery(query, map[string]any{"level": "drawer"})
	if err != nil {
		return nil, err
	}

	for _, candidate := range candidates {
		obsEmbedding, err := g.Embedder.Embed(&candidate.Obs)
		if err != nil {
			return nil, err
		}
		semanticScore := CosineSim(queryEmbedding, obsEmbedding.Drawer)

		depthPenalty := 1.0
		if candidate.Depth != 0 {
			depthPenalty = 1.0 / (1.0 + float64(candidate.Depth))
		}
		bestEdgeWeight := 1.0
		if candidate.Depth > 0 {
			incoming, err := g.Store.GetRelations(candidate.Obs.ID)
			if err != nil {
				return nil, err
			}
			maxW := 0.0
			for i := range incoming {
				r := incoming[i]
				conf := r.Confidence
				if !r.ConfSet {
					conf = r.Strength
				}
				w := r.Strength * conf
				if w > maxW {
					maxW = w
				}
			}
			bestEdgeWeight = maxW
		}
		graphScore := bestEdgeWeight * depthPenalty

		ageMs := float64(timeNowMs() - candidate.Obs.CreatedAt)
		temporalScore := math.Exp(-ageMs / (30.0 * 24 * 60 * 60 * 1000))

		centralityScore := 0.0 // project_centrality — absent locally

		candidate.Score = semanticScore*0.4 + graphScore*0.25 + temporalScore*0.2 + centralityScore*0.15
	}
	_ = minStrength
	_ = hasMin
	return candidates, nil
}

func containsProv(list []RelationProvenance, p RelationProvenance) bool {
	for _, v := range list {
		if v == p {
			return true
		}
	}
	return false
}

// toFixed2 — JS n.toFixed(2) ("1.00" style, 2 decimals of the double value).
func toFixed2(n float64) string {
	return fmt.Sprintf("%.2f", n)
}

func timeNowMs() int64 { return time.Now().UnixMilli() }
