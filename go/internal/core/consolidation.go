// Package core — port of src/core/consolidation.ts.
//
// Parity notes:
//   - roomGroups iterates in INSERTION order (JS Map) → ordered rooms slice.
//   - saliency / contradiction_count / project_centrality columns don't exist
//     locally → TS arithmetic yields NaN; replicate exact NaN flow.
//   - formBelief sorts observations by saliency (NaN comparator → no-op, but
//     keeps first element) and statement = content.slice(0, 200) (UTF-16).
package core

import (
	"crypto/rand"
	"encoding/hex"
	"math"
)

const (
	similarityThreshold         = 0.75
	minGroupSize                = 3
	minContradictionClusterSize = 2

	autoFormMinObs      = 5
	autoFormMinSaliency = 0.6
	autoFormMinAgeDays  = 7

	// BELIEF_* / STALE_* — ported from src/core/consolidation.ts where they
	// are exported but unused (kept for the Fase-4 lifecycle work).
	beliefReinforcementDelta = 0.05 //nolint:unused // TS parity
	beliefDecayDelta         = 0.10 //nolint:unused // TS parity
	rationaleDecayBonus      = 0.10 //nolint:unused // TS parity
	beliefMinConfidence      = 0.10 //nolint:unused // TS parity

	staleBeliefDays = 30 //nolint:unused // TS parity
)

type roomGroup struct {
	room string
	obs  []Observation
}

type ConsolidationPipeline struct {
	Store    Store
	Vectors  Vectors
	Embedder Embedder
}

func NewConsolidationPipeline(store Store, vectors Vectors, embedder Embedder) *ConsolidationPipeline {
	return &ConsolidationPipeline{Store: store, Vectors: vectors, Embedder: embedder}
}

func (c *ConsolidationPipeline) Consolidate(project string, since int64) (ConsolidationResult, error) {
	start := timeNowMs()
	var beliefsFormed, beliefsUpdated, obsProcessed, obsSuperseded int64
	contradictionClusters := []ContradictionCluster{}

	roomGroups, err := c.groupByRoom(project, since)
	if err != nil {
		return ConsolidationResult{}, err
	}
	for _, g := range roomGroups {
		obsProcessed += int64(len(g.obs))
	}

	// v0.4: identify contradiction clusters before forming beliefs.
	for _, g := range roomGroups {
		cluster, err := c.findContradictionCluster(g.room, g.obs)
		if err != nil {
			return ConsolidationResult{}, err
		}
		if cluster != nil {
			contradictionClusters = append(contradictionClusters, *cluster)
		}
	}

	for _, g := range roomGroups {
		observations := g.obs
		if len(observations) < minGroupSize {
			continue
		}

		// Check if belief already exists for this room.
		existingBeliefs, err := c.Store.ListBeliefs(project, 0)
		if err != nil {
			return ConsolidationResult{}, err
		}
		var existingForRoom []Belief
		for _, b := range existingBeliefs {
			if containsSubstr(b.Statement, g.room) || anyEvidenceIn(b.EvidenceIDs, observations) {
				existingForRoom = append(existingForRoom, b)
			}
		}

		belief, err := c.FormBelief(observations, project, g.room)
		if err != nil {
			return ConsolidationResult{}, err
		}
		if belief != nil {
			if len(existingForRoom) > 0 {
				existing := existingForRoom[0]
				// [...new Set([...existing, ...belief])] — insertion-ordered union.
				seen := map[string]bool{}
				var merged []string
				for _, id := range append(append([]string{}, existing.EvidenceIDs...), belief.EvidenceIDs...) {
					if !seen[id] {
						seen[id] = true
						merged = append(merged, id)
					}
				}
				if err := c.Store.UpdateBelief(existing.ID, map[string]any{
					"evidence_ids": merged,
					"updated_at":   timeNowMs(),
				}); err != nil {
					return ConsolidationResult{}, err
				}
				beliefsUpdated++
			} else {
				if err := c.Store.SaveBelief(*belief); err != nil {
					return ConsolidationResult{}, err
				}
				beliefsFormed++
				for _, obsID := range belief.EvidenceIDs {
					if err := c.Store.MarkSuperseded(obsID, belief.ID); err != nil {
						return ConsolidationResult{}, err
					}
					obsSuperseded++
				}
				// TS: _updateRoomCentrality(room, project, observations.length)
				// → store.update with project_centrality column → SqliteError
				// (no such column). Replicate via the same dynamic update.
				obsByRoom, err := c.Store.GetObsByRoom(g.room, project, 50)
				if err != nil {
					return ConsolidationResult{}, err
				}
				for _, o := range obsByRoom {
					if err := c.Store.Update(o.ID, map[string]any{
						"project_centrality": math.Min(1, 0+0.05), // (centrality ?? NaN) + 0.05 = NaN (column absent)
						"updated_at":         timeNowMs(),
					}); err != nil {
						return ConsolidationResult{}, err
					}
				}
			}
		}
	}

	return ConsolidationResult{
		BeliefsFormed:         beliefsFormed,
		BeliefsUpdated:        beliefsUpdated,
		ObsProcessed:          obsProcessed,
		ObsSuperseded:         obsSuperseded,
		DurationMs:            timeNowMs() - start,
		ContradictionClusters: contradictionClusters,
	}, nil
}

// findBeliefs / _autoFormBeliefs — v0.5. Never dispatched by the 27 tools, but
// ported for contract completeness. saliency (undefined) → NaN flows:
//
//	avgSal = NaN → `NaN < 0.6` false → does NOT skip;
//	allContradictions = NaN → `NaN > obs.length` false → does NOT skip.
func (c *ConsolidationPipeline) FindBeliefs(project string) ([]Belief, error) {
	result := []Belief{}
	observations, err := c.Store.GetAll(project, 100000)
	if err != nil {
		return nil, err
	}
	now := timeNowMs()
	minAge := int64(float64(now) - autoFormMinAgeDays*24*60*60*1000)

	var rooms []roomGroup
	roomIdx := map[string]int{}
	for _, o := range observations {
		if o.DeletedAt != nil || o.ArchivedAt != nil {
			continue
		}
		r := optString(o.Room)
		if r == "" {
			r = "(none)" // o.room ?? "(none)"
		}
		if idx, ok := roomIdx[r]; ok {
			rooms[idx].obs = append(rooms[idx].obs, o)
		} else {
			roomIdx[r] = len(rooms)
			rooms = append(rooms, roomGroup{room: r, obs: []Observation{o}})
		}
	}

	for _, g := range rooms {
		if len(g.obs) < autoFormMinObs {
			continue
		}
		oldest := float64(now)
		for _, o := range g.obs {
			if float64(o.CreatedAt) < oldest {
				oldest = float64(o.CreatedAt)
			}
		}
		if oldest > float64(minAge) {
			continue
		}
		// TS: `obs.reduce((s, o) => s + o.saliency, 0)` → s + undefined = NaN
		// (saliency doesn't exist in the local schema), so avgSal is NaN and
		// `NaN < x` is false — the guard NEVER fires. Replicated exactly.
		avgSal := math.NaN() / float64(len(g.obs)) //nolint:staticcheck // TS parity (NaN comparison intentional)
		if avgSal < autoFormMinSaliency {          //nolint:staticcheck // TS parity
			continue
		}
		allContradictions := math.NaN()              // s + undefined = NaN
		if allContradictions > float64(len(g.obs)) { //nolint:staticcheck // TS parity
			continue
		}
		belief, err := c.FormBelief(g.obs, project, g.room)
		if err != nil {
			return nil, err
		}
		if belief != nil {
			if err := c.Store.SaveBelief(*belief); err != nil {
				return nil, err
			}
			result = append(result, *belief)
		}
	}
	return result, nil
}

func (c *ConsolidationPipeline) FormBelief(observations []Observation, project, room string) (*Belief, error) {
	if len(observations) < minGroupSize {
		return nil, nil
	}

	// v0.5 — evidence weights: avg confidence of non-AMBIGUOUS incoming
	// relations, or 1.0 if none.
	evidenceWeights := []float64{}
	for i := range observations {
		obs := observations[i]
		incomingRels, err := c.Store.GetRelations(obs.ID)
		if err != nil {
			return nil, err
		}
		var goodRels []Relation
		for _, r := range incomingRels {
			prov := r.Provenance
			if !r.ProvSet {
				prov = "INFERRED"
			}
			if prov != "AMBIGUOUS" {
				goodRels = append(goodRels, r)
			}
		}
		if len(goodRels) > 0 {
			sum := 0.0
			for _, r := range goodRels {
				conf := r.Confidence
				if !r.ConfSet {
					conf = r.Strength
				}
				sum += conf
			}
			evidenceWeights = append(evidenceWeights, sum/float64(len(goodRels)))
		} else {
			evidenceWeights = append(evidenceWeights, 1.0)
		}
	}

	// Pairwise cosine similarity — skip if avg < threshold.
	totalSim := 0.0
	pairCount := 0
	embeddings := map[string][]float64{}
	for i := range observations {
		obs := observations[i]
		embs, err := c.Embedder.Embed(&obs)
		if err == nil { // catch → skip
			embeddings[obs.ID] = embs.Drawer
		}
	}

	var ids []string // observations.filter(o => embeddings.has(o.id))
	for _, o := range observations {
		if _, ok := embeddings[o.ID]; ok {
			ids = append(ids, o.ID)
		}
	}
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			embA, okA := embeddings[ids[i]]
			embB, okB := embeddings[ids[j]]
			if okA && okB {
				totalSim += CosineSim(embA, embB)
				pairCount++
			}
		}
	}
	if pairCount == 0 {
		return nil, nil
	}
	avgSim := totalSim / float64(pairCount)
	if avgSim < similarityThreshold {
		return nil, nil
	}

	// Form belief. TS: sort by saliency (undefined → NaN comparator → stable
	// no-op; array order preserved) then central = observations[0].
	// NOTE: JS .sort() mutates; subsequent evidence_ids use the same order.
	avgSaliency := math.NaN() // (s + undefined)/n
	avgEvidenceWeight := 0.0
	{
		var s float64
		for _, w := range evidenceWeights {
			s += w
		}
		avgEvidenceWeight = s / float64(len(evidenceWeights))
	}
	centralObs := observations[0]
	now := timeNowMs()

	statement := utf16Slice0(centralObs.Content, 200) // (centralObs?.content ?? room).slice(0, 200)

	return &Belief{
		ID:             randomUUID(),
		Project:        project,
		Statement:      statement,
		Confidence:     math.Min(1, avgSaliency*avgEvidenceWeight), //nolint:staticcheck // TS parity: NaN → JSON null (JSJSON handles it)
		EvidenceIDs:    idsOf(observations),
		ContradictedBy: []string{},
		Pinned:         false,
		CreatedAt:      now,
		UpdatedAt:      now,
		DeletedAt:      nil,
	}, nil
}

func idsOf(observations []Observation) []string {
	out := []string{}
	for _, o := range observations {
		out = append(out, o.ID)
	}
	return out
}

func (c *ConsolidationPipeline) UpdateBeliefConfidence(beliefID, contradictionID string) error {
	belief, ok, err := c.Store.GetBelief(beliefID)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	newConfidence := math.Max(0.1, belief.Confidence-0.1)
	contr := append(append([]string{}, belief.ContradictedBy...), contradictionID)
	return c.Store.UpdateBelief(beliefID, map[string]any{
		"confidence":      newConfidence,
		"contradicted_by": contr,
		"updated_at":      timeNowMs(),
	})
}

func (c *ConsolidationPipeline) findContradictionCluster(room string, observations []Observation) (*ContradictionCluster, error) {
	idSet := map[string]bool{}
	var clusterIDs []string // Set insertion order
	clusterSet := map[string]bool{}
	addCluster := func(id string) {
		if !clusterSet[id] {
			clusterSet[id] = true
			clusterIDs = append(clusterIDs, id)
		}
	}
	var relationCount int64

	for _, obs := range observations {
		idSet[obs.ID] = true
	}
	for _, obs := range observations {
		relations, err := c.Store.GetRelations(obs.ID)
		if err != nil {
			return nil, err
		}
		for _, rel := range relations {
			if rel.Type != "contradicts" {
				continue
			}
			otherID := rel.SourceID
			if rel.SourceID == obs.ID {
				otherID = rel.TargetID
			}
			if !idSet[otherID] {
				continue
			}
			addCluster(obs.ID)
			addCluster(otherID)
			relationCount++
		}
	}

	if len(clusterIDs) < minContradictionClusterSize {
		return nil, nil
	}
	return &ContradictionCluster{Topic: room, Observations: clusterIDs, RelationCount: relationCount}, nil
}

func (c *ConsolidationPipeline) groupByRoom(project string, since int64) ([]roomGroup, error) {
	all, err := c.Store.GetAll(project, 10000)
	if err != nil {
		return nil, err
	}
	var groups []roomGroup
	idx := map[string]int{}
	for _, obs := range all {
		if obs.DeletedAt != nil {
			continue
		}
		if obs.CreatedAt < since {
			continue
		}
		if obs.Room == nil || *obs.Room == "" { // !obs.room
			continue
		}
		room := *obs.Room
		if i, ok := idx[room]; ok {
			groups[i].obs = append(groups[i].obs, obs)
		} else {
			idx[room] = len(groups)
			groups = append(groups, roomGroup{room: room, obs: []Observation{obs}})
		}
	}
	return groups, nil
}

// containsSubstr — String.prototype.includes (naive byte compare OK for the
// fixture's ASCII data; held to UTF-16 via utf16 helpers where relevant).
func containsSubstr(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func anyEvidenceIn(evidenceIDs []string, observations []Observation) bool {
	for _, id := range evidenceIDs {
		for _, o := range observations {
			if o.ID == id {
				return true
			}
		}
	}
	return false
}

func randomUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
