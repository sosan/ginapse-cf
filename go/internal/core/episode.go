// Package core — port of src/core/episode.ts.
package core

import (
	"math"
	"sort"
)

const (
	episodeTemporalWindow = 6 * 60 * 60 * 1000.0 // ±6 hours
	maxEpisodeSize        = 15
	episodeCacheTTL       = 5 * 60 * 1000.0
)

type EpisodeOpts struct {
	TemporalWindowMs *float64
	GraphDepth       *int
	MaxSize          *int
	IncludeBeliefs   *bool
}

type EpisodeReconstructor struct {
	Store   Store
	Vectors Vectors

	cache map[string]episodeCacheEntry
}

type episodeCacheEntry struct {
	episode Episode
	at      int64
}

func NewEpisodeReconstructor(store Store, vectors Vectors) *EpisodeReconstructor {
	return &EpisodeReconstructor{Store: store, Vectors: vectors, cache: map[string]episodeCacheEntry{}}
}

func (e *EpisodeReconstructor) Reconstruct(anchor Observation, opts EpisodeOpts) (Episode, error) {
	temporalWindowMs := episodeTemporalWindow
	if opts.TemporalWindowMs != nil {
		temporalWindowMs = *opts.TemporalWindowMs
	}
	graphDepth := 2
	if opts.GraphDepth != nil {
		graphDepth = *opts.GraphDepth
	}
	maxSize := maxEpisodeSize
	if opts.MaxSize != nil {
		maxSize = *opts.MaxSize
	}
	includeBeliefs := true
	if opts.IncludeBeliefs != nil {
		includeBeliefs = *opts.IncludeBeliefs
	}

	if cached, ok := e.cache[anchor.ID]; ok && timeNowMs()-cached.at < int64(episodeCacheTTL) {
		return cached.episode, nil
	}

	// 1. Temporal expansion
	temporal, err := e.temporalExpand(anchor, temporalWindowMs)
	if err != nil {
		return Episode{}, err
	}

	// 2. Graph expansion (BFS depth N)
	related, err := e.graphExpand([]string{anchor.ID}, graphDepth, 0.2)
	if err != nil {
		return Episode{}, err
	}

	// 3. Topic siblings (same room)
	siblings, err := e.topicSiblings(anchor, 5)
	if err != nil {
		return Episode{}, err
	}

	// 4. Belief overlay
	var beliefs []Belief = []Belief{}
	if includeBeliefs {
		beliefs, err = e.Store.ListBeliefs(anchor.Project, 0.5)
		if err != nil {
			return Episode{}, err
		}
	}

	// 5. Merge and cap at maxSize
	allObs := mergeAndRank(anchor, temporal, related, siblings, maxSize)

	// 6. Compute coherence score
	coherence := coherenceScore(allObs)

	episode := Episode{
		Anchor:        anchor,
		Temporal:      filterNotNilID(temporal, anchor.ID, allObs, false),
		Related:       filterNotNilID(related, anchor.ID, allObs, false),
		TopicSiblings: filterNotNilID(siblings, anchor.ID, allObs, true),
		Beliefs:       beliefsBelongingTo(beliefs, allObs),
		Coherence:     coherence,
	}

	e.cache[anchor.ID] = episodeCacheEntry{episode, timeNowMs()}
	return episode, nil
}

func (e *EpisodeReconstructor) temporalExpand(anchor Observation, windowMs float64) ([]Observation, error) {
	from := int64(float64(anchor.CreatedAt) - windowMs)
	to := int64(float64(anchor.CreatedAt) + windowMs)
	return e.Store.GetByTimeRange(anchor.Project, from, to)
}

func (e *EpisodeReconstructor) graphExpand(anchorIDs []string, maxDepth int, minStrength float64) ([]Observation, error) {
	visited := map[string]bool{}
	for _, id := range anchorIDs {
		visited[id] = true
	}
	type qItem struct {
		id           string
		currentDepth int
	}
	var queue []qItem
	for _, id := range anchorIDs {
		queue = append(queue, qItem{id, 0})
	}
	var result []Observation

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.currentDepth >= maxDepth {
			continue
		}
		relations, err := e.Store.GetRelations(cur.id)
		if err != nil {
			return nil, err
		}
		for i := range relations {
			rel := relations[i]
			if rel.Strength < minStrength {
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
			obs, ok, err := e.Store.GetByID(nextID)
			if err != nil {
				return nil, err
			}
			if !ok || obs.DeletedAt != nil {
				continue
			}
			result = append(result, obs)
			queue = append(queue, qItem{nextID, cur.currentDepth + 1})
		}
	}
	return result, nil
}

func (e *EpisodeReconstructor) topicSiblings(anchor Observation, limit int) ([]Observation, error) {
	if anchor.Room == nil {
		return nil, nil
	}
	obs, err := e.Store.GetObsByRoom(*anchor.Room, anchor.Project, int64(limit+1))
	if err != nil {
		return nil, err
	}
	var out []Observation
	for _, o := range obs {
		if o.ID != anchor.ID {
			out = append(out, o)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func mergeAndRank(anchor Observation, temporal, related, siblings []Observation, maxSize int) []Observation {
	seen := map[string]bool{anchor.ID: true}
	result := []Observation{anchor}

	groups := [][]Observation{
		filterSeen(temporal, seen, len(result) < maxSize),
		filterSeen(related, seen, len(result) < maxSize),
		filterSeen(siblings, seen, len(result) < maxSize),
	}

	for _, group := range groups {
		for _, o := range group {
			if len(result) >= maxSize {
				break
			}
			if seen[o.ID] {
				continue
			}
			seen[o.ID] = true
			result = append(result, o)
		}
		if len(result) >= maxSize {
			break
		}
	}

	sort.SliceStable(result, func(i, j int) bool {
		return obsRankScore(result[i]) > obsRankScore(result[j])
	})
	if len(result) > maxSize {
		result = result[:maxSize]
	}
	return result
}

// obsRankScore — (saliency ?? 0.5)*0.6 + (project_centrality ?? 0)*0.3 + strength*0.1
func obsRankScore(o Observation) float64 {
	return 0.5*0.6 + 0.0*0.3 + o.Strength*0.1
}

func filterSeen(list []Observation, seen map[string]bool, _ bool) []Observation {
	out := []Observation{}
	for _, o := range list {
		if !seen[o.ID] {
			out = append(out, o)
		}
	}
	return out
}

// filterNotNilID — TS .filter(o => o.id !== anchor.id) (+ !allObs.some for
// siblings). Returns arrays (never nil → JSON []).
func filterNotNilID(list []Observation, anchorID string, allObs []Observation, excludeMerged bool) []Observation {
	merged := map[string]bool{}
	for _, o := range allObs {
		merged[o.ID] = true
	}
	out := []Observation{}
	for _, o := range list {
		if o.ID == anchorID {
			continue
		}
		if excludeMerged && merged[o.ID] {
			continue
		}
		out = append(out, o)
	}
	return out
}

func beliefsBelongingTo(beliefs []Belief, allObs []Observation) []Belief {
	ids := map[string]bool{}
	for _, o := range allObs {
		ids[o.ID] = true
	}
	out := []Belief{}
	for _, b := range beliefs {
		belongs := false
		for _, eid := range b.EvidenceIDs {
			if ids[eid] {
				belongs = true
				break
			}
		}
		if belongs {
			out = append(out, b)
		}
	}
	return out
}

func coherenceScore(observations []Observation) float64 {
	if len(observations) < 2 {
		return 1.0
	}

	timestamps := make([]float64, len(observations))
	for i, o := range observations {
		timestamps[i] = float64(o.CreatedAt)
	}
	var sum float64
	for _, t := range timestamps {
		sum += t
	}
	mean := sum / float64(len(timestamps))
	var variance float64
	for _, t := range timestamps {
		variance += (t - mean) * (t - mean)
	}
	variance /= float64(len(timestamps))
	stdDev := math.Sqrt(variance)
	temporalScore := 1 / (1 + stdDev/(24*60*60*1000))

	relationCount := 0.0
	for _, o := range observations {
		_ = o
		relationCount += float64(len(observations)-1) * 0.1
	}
	densityScore := math.Min(1, relationCount/float64(len(observations)))

	// saliencyScore = sum(saliency ?? 0.5) / n = 0.5 (column absent locally)
	saliencyScore := 0.5

	return temporalScore*0.4 + densityScore*0.3 + saliencyScore*0.3
}
