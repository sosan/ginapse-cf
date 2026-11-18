// topology.go — port of src/core/topology.ts (ProjectTopology, v0.5).
//
// Room-level frequency, room-level PageRank (with frequency fallback below
// 20 cross-room relations), knowledge gaps, contradiction clusters,
// orphaned observations, knowledge hubs, rationale coverage, low-confidence
// edges, stale beliefs. Cached per project; invalidated by a count +
// max(updated_at) fingerprint.
package core

import (
	"fmt"
	"sort"

	"time"
)

// Thresholds — TS constants.
const (
	frequencyFallbackCrossRoomThreshold = 20
	pageRankDamping                     = 0.85
	pageRankIterations                  = 30
	knowledgeGapMinObs                  = 3
	// staleBeliefDays lives in consolidation.go (same TS constant).
	lowConfidenceThreshold = 0.70
	dayMS                  = int64(24 * 60 * 60 * 1000)
)

// ── Result types (TS names preserved) ─────────

type KnowledgeHub struct {
	ObservationID  string  `json:"observation_id"`
	Room           string  `json:"room"`
	Title          string  `json:"title"`
	RelationDegree int64   `json:"relation_degree"`
	Saliency       float64 `json:"saliency"`
}

type ContradictionClusterResult struct {
	Topic        string          `json:"topic"`
	Room         string          `json:"room"`
	Observations []ObsRefSnippet `json:"observations"`
}

type ObsRefSnippet struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

type KnowledgeGap struct {
	Room              string `json:"room"`
	ObservationCount  int    `json:"observation_count"`
	Reason            string `json:"reason"` // "sparse_room" | "missing_room"
	SuggestedTopicKey string `json:"suggested_topic_key,omitempty"`
}

type SuggestedTopic struct {
	TopicKey  string  `json:"topic_key"`
	Reason    string  `json:"reason"` // "low_freq_high_centrality" | "missing_adjacent_room"
	Rationale string  `json:"rationale"`
	Score     float64 `json:"score"`
}

type LowConfidenceEdge struct {
	SourceID   string  `json:"source_id"`
	TargetID   string  `json:"target_id"`
	Type       string  `json:"type"`
	Confidence float64 `json:"confidence"`
	Provenance string  `json:"provenance"`
}

// TopicNode — TS TopicNode (types.ts).
type TopicNode struct {
	Room         string  `json:"room"`
	ObsCount     int     `json:"obs_count"`
	Frequency    float64 `json:"frequency"`
	Centrality   float64 `json:"centrality"`
	AvgSaliency  float64 `json:"avg_saliency"`
	BeliefCount  int     `json:"belief_count"`
	LastActivity int64   `json:"last_activity"`
}

type TopologyResult struct {
	Project                string                       `json:"project"`
	TotalObservations      int                          `json:"total_observations"`
	TotalRelations         float64                      `json:"total_relations"`
	TotalRooms             int                          `json:"total_rooms"`
	Topics                 []TopicNode                  `json:"topics"`
	CrossRoomRelationCount int                          `json:"cross_room_relation_count"`
	UsesFrequencyFallback  bool                         `json:"uses_frequency_fallback"`
	ComputedAt             int64                        `json:"computed_at"`
	KnowledgeHubs          []KnowledgeHub               `json:"knowledge_hubs"`
	Orphaned               []OrphanedObs                `json:"orphaned"`
	ContradictionClusters  []ContradictionClusterResult `json:"contradiction_clusters"`
	KnowledgeGaps          []KnowledgeGap               `json:"knowledge_gaps"`
	SuggestedTopics        []SuggestedTopic             `json:"suggested_topics"`
	RationaleCoverage      float64                      `json:"rationale_coverage"`
	LowConfidenceEdges     []LowConfidenceEdge          `json:"low_confidence_edges"`
}

type OrphanedObs struct {
	ID    string  `json:"id"`
	Title string  `json:"title"`
	Room  *string `json:"room"`
}

type GrowthResult struct {
	Project           string           `json:"project"`
	TotalObservations int              `json:"total_observations"`
	TotalBeliefs      int              `json:"total_beliefs"`
	KnowledgeGrowth   []GrowthDay      `json:"knowledge_growth"`
	TopicEvolution    []TopicEvolution `json:"topic_evolution"`
	StaleBeliefs      []StaleBelief    `json:"stale_beliefs"`
}

type GrowthDay struct {
	Date        string `json:"date"`
	ObsCount    int    `json:"obs_count"`
	BeliefCount int    `json:"belief_count"`
}

type TopicEvolution struct {
	Topic      string `json:"topic"`
	FirstSeen  int64  `json:"first_seen"`
	PeakedAt   *int64 `json:"peaked_at"`
	DeclinedAt *int64 `json:"declined_at"`
	ObsCount   int    `json:"obs_count"`
}

type StaleBelief struct {
	BeliefID          string `json:"belief_id"`
	Statement         string `json:"statement"`
	DaysSinceEvidence int64  `json:"days_since_evidence"`
}

// topologyCacheEntry — per-project memo.
type topologyCacheEntry[T any] struct {
	result      T
	computedAt  int64
	fingerprint string
}

// ProjectTopology — TS class port. Store is the core port; vectors reserved
// (TS: "reserved for future per-room centroid operations").
type ProjectTopology struct {
	store Store

	topologyCache      map[string]*topologyCacheEntry[*TopologyResult]
	growthCache        map[string]*topologyCacheEntry[*GrowthResult]
	projectFingerprint map[string]string
}

func NewProjectTopology(store Store) *ProjectTopology {
	return &ProjectTopology{
		store:              store,
		topologyCache:      map[string]*topologyCacheEntry[*TopologyResult]{},
		growthCache:        map[string]*topologyCacheEntry[*GrowthResult]{},
		projectFingerprint: map[string]string{},
	}
}

// fingerprint — count + max(updated_at): invalidates when either changes.
func topologyFingerprint(observations []Observation) string {
	count := len(observations)
	maxUpdated := int64(0)
	for i := range observations {
		if observations[i].UpdatedAt > maxUpdated {
			maxUpdated = observations[i].UpdatedAt
		}
	}
	return fmt.Sprintf("%d:%d", count, maxUpdated)
}

// Invalidate — drop caches for a project.
func (t *ProjectTopology) Invalidate(project string) {
	delete(t.topologyCache, project)
	delete(t.growthCache, project)
	delete(t.projectFingerprint, project)
}

// Compute — TS compute(project, forceRefresh).
func (t *ProjectTopology) Compute(project string, forceRefresh bool) (*TopologyResult, error) {
	observations, err := t.store.GetAll(project, 100_000)
	if err != nil {
		return nil, err
	}
	fp := topologyFingerprint(observations)
	if !forceRefresh {
		if cached := t.topologyCache[project]; cached != nil && cached.fingerprint == fp {
			return cached.result, nil
		}
	}
	result := t.computeTopology(project, observations)
	t.topologyCache[project] = &topologyCacheEntry[*TopologyResult]{
		result: result, computedAt: timeNowMs(), fingerprint: fp,
	}
	t.projectFingerprint[project] = fp
	return result, nil
}

// ComputeGrowth — TS computeGrowth(project, forceRefresh).
func (t *ProjectTopology) ComputeGrowth(project string, forceRefresh bool) (*GrowthResult, error) {
	observations, err := t.store.GetAll(project, 100_000)
	if err != nil {
		return nil, err
	}
	fp := topologyFingerprint(observations)
	if !forceRefresh {
		if cached := t.growthCache[project]; cached != nil && cached.fingerprint == fp {
			return cached.result, nil
		}
	}
	result := t.computeGrowth(project, observations)
	t.growthCache[project] = &topologyCacheEntry[*GrowthResult]{
		result: result, computedAt: timeNowMs(), fingerprint: fp,
	}
	t.projectFingerprint[project] = fp
	return result, nil
}

// computeTopology — TS _computeTopology.
func (t *ProjectTopology) computeTopology(project string, observations []Observation) *TopologyResult {
	total := len(observations)

	// Group by room (skip deleted/archived).
	byRoom := map[string][]*Observation{}
	for i := range observations {
		o := &observations[i]
		if o.DeletedAt != nil || o.ArchivedAt != nil {
			continue
		}
		room := "(none)"
		if o.Room != nil {
			room = *o.Room
		}
		byRoom[room] = append(byRoom[room], o)
	}

	// 1. Room frequency.
	roomFrequency := map[string]float64{}
	for room, obs := range byRoom {
		roomFrequency[room] = float64(len(obs)) / float64(max(total, 1))
	}

	// 2-4. Room graph: cross-room edges inferred from shared topic_keys.
	roomGraph := map[string]map[string]bool{}
	for room := range byRoom {
		roomGraph[room] = map[string]bool{}
	}
	crossRoomCount := 0
	topicRoomSet := map[string]map[string]bool{}
	for i := range observations {
		o := &observations[i]
		if o.TopicKey == nil {
			continue
		}
		room := "(none)"
		if o.Room != nil {
			room = *o.Room
		}
		set := topicRoomSet[*o.TopicKey]
		if set == nil {
			set = map[string]bool{}
			topicRoomSet[*o.TopicKey] = set
		}
		set[room] = true
	}
	for _, rooms := range topicRoomSet {
		arr := make([]string, 0, len(rooms))
		for r := range rooms {
			arr = append(arr, r)
		}
		for i := 0; i < len(arr); i++ {
			for j := i + 1; j < len(arr); j++ {
				a, b := arr[i], arr[j]
				if roomGraph[a] == nil {
					roomGraph[a] = map[string]bool{}
				}
				if roomGraph[b] == nil {
					roomGraph[b] = map[string]bool{}
				}
				roomGraph[a][b] = true
				roomGraph[b][a] = true
				crossRoomCount++
			}
		}
	}

	// 3. Room PageRank (damped, 30 iterations).
	roomPR := map[string]float64{}
	for room := range byRoom {
		roomPR[room] = 1.0 / float64(len(byRoom))
	}
	if len(byRoom) > 0 {
		for iter := 0; iter < pageRankIterations; iter++ {
			newPR := map[string]float64{}
			for room := range byRoom {
				newPR[room] = (1 - pageRankDamping) / float64(len(byRoom))
			}
			for room, neighbors := range roomGraph {
				if len(neighbors) == 0 {
					newPR[room] += pageRankDamping * roomPR[room]
				} else {
					share := pageRankDamping * roomPR[room] / float64(len(neighbors))
					for n := range neighbors {
						newPR[n] += share
					}
				}
			}
			for k, v := range newPR {
				roomPR[k] = v
			}
		}
	}

	// 5. Frequency fallback vs PageRank.
	usesFrequencyFallback := crossRoomCount < frequencyFallbackCrossRoomThreshold
	centralScore := func(room string) float64 {
		if usesFrequencyFallback {
			return roomFrequency[room]
		}
		return roomPR[room]
	}

	// 6. TopicNode list.
	topics := make([]TopicNode, 0, len(byRoom))
	for room, obs := range byRoom {
		lastActivity := int64(0)
		saliencySum := 0.0
		for _, o := range obs {
			if o.CreatedAt > lastActivity {
				lastActivity = o.CreatedAt
			}
			saliencySum += o.Saliency
		}
		topics = append(topics, TopicNode{
			Room:         room,
			ObsCount:     len(obs),
			Frequency:    roomFrequency[room],
			Centrality:   centralScore(room),
			AvgSaliency:  saliencySum / float64(len(obs)),
			BeliefCount:  0, // populated in computeGrowthWithBeliefs
			LastActivity: lastActivity,
		})
	}
	sort.SliceStable(topics, func(i, j int) bool { return topics[i].Centrality > topics[j].Centrality })

	// 7. Orphaned (relation_degree == 0).
	orphaned := []OrphanedObs{}
	for i := range observations {
		o := &observations[i]
		if o.RelationDegree == 0 {
			orphaned = append(orphaned, OrphanedObs{ID: o.ID, Title: o.Title, Room: o.Room})
		}
	}

	// 8. Knowledge hubs (top 10 by relation_degree).
	hubObs := make([]*Observation, 0, len(observations))
	for i := range observations {
		if observations[i].RelationDegree > 0 {
			hubObs = append(hubObs, &observations[i])
		}
	}
	sort.SliceStable(hubObs, func(i, j int) bool {
		return hubObs[i].RelationDegree > hubObs[j].RelationDegree
	})
	if len(hubObs) > 10 {
		hubObs = hubObs[:10]
	}
	knowledgeHubs := make([]KnowledgeHub, 0, len(hubObs))
	for _, o := range hubObs {
		room := "(none)"
		if o.Room != nil {
			room = *o.Room
		}
		knowledgeHubs = append(knowledgeHubs, KnowledgeHub{
			ObservationID:  o.ID,
			Room:           room,
			Title:          o.Title,
			RelationDegree: o.RelationDegree,
			Saliency:       o.Saliency,
		})
	}

	// 9. Contradiction clusters (contradiction_count > 0, ≥2 per room).
	contradictionClusters := []ContradictionClusterResult{}
	byRoomContradicted := map[string][]*Observation{}
	for i := range observations {
		if observations[i].ContradictionCount > 0 {
			room := "(none)"
			if observations[i].Room != nil {
				room = *observations[i].Room
			}
			byRoomContradicted[room] = append(byRoomContradicted[room], &observations[i])
		}
	}
	for room, obs := range byRoomContradicted {
		if len(obs) < 2 {
			continue
		}
		snippets := make([]ObsRefSnippet, 0, 5)
		for i, o := range obs {
			if i >= 5 {
				break
			}
			content := o.Content
			if len(content) > 200 {
				content = content[:200]
			}
			snippets = append(snippets, ObsRefSnippet{ID: o.ID, Content: content})
		}
		contradictionClusters = append(contradictionClusters, ContradictionClusterResult{
			Topic: room, Room: room, Observations: snippets,
		})
	}

	// 10. Knowledge gaps (rooms with < 3 obs).
	knowledgeGaps := []KnowledgeGap{}
	for room, obs := range byRoom {
		if len(obs) < knowledgeGapMinObs {
			knowledgeGaps = append(knowledgeGaps, KnowledgeGap{
				Room: room, ObservationCount: len(obs), Reason: "sparse_room",
			})
		}
	}

	// 11. Suggested topics (TS quirk preserved: fires on high frequency +
	// LOW centrality despite the reason label).
	suggestedTopics := []SuggestedTopic{}
	for _, topic := range topics {
		if topic.Frequency > 0.1 && topic.Centrality < 0.05 {
			suggestedTopics = append(suggestedTopics, SuggestedTopic{
				TopicKey:  topic.Room,
				Reason:    "low_freq_high_centrality",
				Rationale: fmt.Sprintf("Room %q is referenced by many other rooms but lacks direct observations.", topic.Room),
				Score:     topic.Frequency - topic.Centrality,
			})
		}
	}
	sort.SliceStable(suggestedTopics, func(i, j int) bool { return suggestedTopics[i].Score > suggestedTopics[j].Score })
	if len(suggestedTopics) > 10 {
		suggestedTopics = suggestedTopics[:10]
	}

	totalRelations := 0.0
	for i := range observations {
		totalRelations += float64(observations[i].RelationDegree)
	}
	totalRelations /= 2

	return &TopologyResult{
		Project:                project,
		TotalObservations:      total,
		TotalRelations:         totalRelations,
		TotalRooms:             len(byRoom),
		Topics:                 topics,
		CrossRoomRelationCount: crossRoomCount,
		UsesFrequencyFallback:  usesFrequencyFallback,
		ComputedAt:             timeNowMs(),
		KnowledgeHubs:          knowledgeHubs,
		Orphaned:               orphaned,
		ContradictionClusters:  contradictionClusters,
		KnowledgeGaps:          knowledgeGaps,
		SuggestedTopics:        suggestedTopics,
		RationaleCoverage:      0, // computed in ComputeWithRelations
		LowConfidenceEdges:     []LowConfidenceEdge{},
	}
}

// computeGrowth — TS _computeGrowth.
func (t *ProjectTopology) computeGrowth(project string, observations []Observation) *GrowthResult {
	total := len(observations)
	nowMS := timeNowMs()

	// Daily obs counts (last 30 days).
	days := make([]GrowthDay, 0, 30)
	for i := 29; i >= 0; i-- {
		dayStart := (nowMS - int64(i)*dayMS) / dayMS * dayMS
		dayEnd := dayStart + dayMS
		count := 0
		for j := range observations {
			if observations[j].CreatedAt >= dayStart && observations[j].CreatedAt < dayEnd {
				count++
			}
		}
		days = append(days, GrowthDay{
			Date:     unixDay(dayStart),
			ObsCount: count,
		})
	}

	// Topic evolution.
	byRoom := map[string][]*Observation{}
	for i := range observations {
		o := &observations[i]
		if o.DeletedAt != nil || o.ArchivedAt != nil {
			continue
		}
		room := "(none)"
		if o.Room != nil {
			room = *o.Room
		}
		byRoom[room] = append(byRoom[room], o)
	}
	topicEvolution := make([]TopicEvolution, 0, len(byRoom))
	for room, obs := range byRoom {
		sorted := make([]*Observation, len(obs))
		copy(sorted, obs)
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].CreatedAt < sorted[j].CreatedAt })
		firstSeen := int64(0)
		if len(sorted) > 0 {
			firstSeen = sorted[0].CreatedAt
		}

		dayCounts := map[string]int{}
		for _, o := range obs {
			dayCounts[unixDay(o.CreatedAt)]++
		}
		peakDay := ""
		peakCount := 0
		for d, c := range dayCounts {
			if c > peakCount || (c == peakCount && d < peakDay) {
				peakDay, peakCount = d, c
			}
		}
		var peakedAt *int64
		if peakDay != "" {
			ts := unixDayStart(peakDay)
			peakedAt = &ts
		}

		last := int64(0)
		if len(sorted) > 0 {
			last = sorted[len(sorted)-1].CreatedAt
		}
		var declinedAt *int64
		if peakedAt != nil && last < *peakedAt && nowMS-last > staleBeliefDays*dayMS {
			declinedAt = &last
		}

		topicEvolution = append(topicEvolution, TopicEvolution{
			Topic: room, FirstSeen: firstSeen, PeakedAt: peakedAt,
			DeclinedAt: declinedAt, ObsCount: len(obs),
		})
	}

	return &GrowthResult{
		Project:           project,
		TotalObservations: total,
		TotalBeliefs:      0, // populated in ComputeGrowthWithBeliefs
		KnowledgeGrowth:   days,
		TopicEvolution:    topicEvolution,
		StaleBeliefs:      []StaleBelief{},
	}
}

// ComputeWithRelations — TS computeWithRelations: centrality update,
// low-confidence edges, rationale coverage, real contradiction clusters.
func (t *ProjectTopology) ComputeWithRelations(project string, forceRefresh bool) (*TopologyResult, error) {
	baseResult, err := t.Compute(project, forceRefresh)
	if err != nil {
		return nil, err
	}

	observations, err := t.store.GetAll(project, 100_000)
	if err != nil {
		return nil, err
	}
	roomPR := map[string]float64{}
	for _, topic := range baseResult.Topics {
		roomPR[topic.Room] = topic.Centrality
	}
	if err := t.UpdateProjectCentrality(observations, roomPR); err != nil {
		return nil, err
	}

	// Low-confidence edges (AMBIGUOUS provenance or confidence < 0.70).
	lowConfEdges := []LowConfidenceEdge{}
	seen := map[string]bool{}
	for i := range observations {
		rels, err := t.store.GetRelations(observations[i].ID)
		if err != nil {
			return nil, err
		}
		for _, r := range rels {
			provenance := r.Provenance
			if provenance == "" {
				provenance = "INFERRED"
			}
			confidence := r.Confidence
			if !r.ConfSet {
				confidence = r.Strength
			}
			key := r.SourceID + ":" + r.TargetID
			if seen[key] {
				continue
			}
			seen[key] = true
			if provenance == "AMBIGUOUS" || confidence < lowConfidenceThreshold {
				lowConfEdges = append(lowConfEdges, LowConfidenceEdge{
					SourceID: r.SourceID, TargetID: r.TargetID, Type: r.Type,
					Confidence: confidence, Provenance: provenance,
				})
			}
		}
	}
	if len(lowConfEdges) > 50 {
		lowConfEdges = lowConfEdges[:50]
	}
	baseResult.LowConfidenceEdges = lowConfEdges

	// Rationale coverage.
	allBeliefs, err := t.store.ListBeliefs(project, 0)
	if err != nil {
		return nil, err
	}
	if len(allBeliefs) == 0 {
		baseResult.RationaleCoverage = 1.0
	} else {
		withRationale := 0
		for _, belief := range allBeliefs {
			hasRationale := false
			for _, eid := range belief.EvidenceIDs {
				rels, err := t.store.GetRelations(eid)
				if err != nil {
					return nil, err
				}
				for _, r := range rels {
					if r.Type == "rationale_for" {
						hasRationale = true
						break
					}
				}
				if hasRationale {
					break
				}
			}
			if hasRationale {
				withRationale++
			}
		}
		baseResult.RationaleCoverage = float64(withRationale) / float64(len(allBeliefs))
	}

	// Real contradiction clusters from "contradicts" relations.
	contradictionTopicMap := map[string][]ObsRefSnippet{}
	seenInRoom := map[string]bool{}
	for i := range observations {
		o := &observations[i]
		rels, err := t.store.GetRelations(o.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range rels {
			if r.Type != "contradicts" {
				continue
			}
			otherID := r.SourceID
			if r.SourceID == o.ID {
				otherID = r.TargetID
			}
			other, ok, err := t.store.GetByID(otherID)
			if err != nil || !ok {
				continue
			}
			room := "(none)"
			if o.Room != nil {
				room = *o.Room
			}
			if !seenInRoom[o.ID] {
				content := o.Content
				if len(content) > 200 {
					content = content[:200]
				}
				contradictionTopicMap[room] = append(contradictionTopicMap[room], ObsRefSnippet{ID: o.ID, Content: content})
				seenInRoom[o.ID] = true
			}
			if !seenInRoom[otherID] {
				content := other.Content
				if len(content) > 200 {
					content = content[:200]
				}
				contradictionTopicMap[room] = append(contradictionTopicMap[room], ObsRefSnippet{ID: otherID, Content: content})
				seenInRoom[otherID] = true
			}
		}
	}
	realContradictions := []ContradictionClusterResult{}
	for room, items := range contradictionTopicMap {
		if len(items) >= 2 {
			if len(items) > 5 {
				items = items[:5]
			}
			realContradictions = append(realContradictions, ContradictionClusterResult{
				Topic: room, Room: room, Observations: items,
			})
		}
	}
	baseResult.ContradictionClusters = realContradictions

	return baseResult, nil
}

// ComputeGrowthWithBeliefs — TS computeGrowthWithBeliefs.
func (t *ProjectTopology) ComputeGrowthWithBeliefs(project string, forceRefresh bool) (*GrowthResult, error) {
	base, err := t.ComputeGrowth(project, forceRefresh)
	if err != nil {
		return nil, err
	}
	beliefs, err := t.store.ListBeliefs(project, 0)
	if err != nil {
		return nil, err
	}
	base.TotalBeliefs = len(beliefs)
	nowMS := timeNowMs()
	base.StaleBeliefs = []StaleBelief{}
	for _, b := range beliefs {
		if nowMS-b.UpdatedAt > staleBeliefDays*dayMS {
			base.StaleBeliefs = append(base.StaleBeliefs, StaleBelief{
				BeliefID:          b.ID,
				Statement:         b.Statement,
				DaysSinceEvidence: (nowMS - b.UpdatedAt) / dayMS,
			})
		}
	}
	return base, nil
}

// UpdateProjectCentrality — TS 1.6: apply room centrality to observations
// and recompute saliency when changed by more than 0.01.
func (t *ProjectTopology) UpdateProjectCentrality(observations []Observation, roomCentrality map[string]float64) error {
	for i := range observations {
		o := &observations[i]
		room := "(none)"
		if o.Room != nil {
			room = *o.Room
		}
		newCentrality := roomCentrality[room]
		if newCentrality > 1.0 {
			newCentrality = 1.0
		}
		diff := o.ProjectCentrality - newCentrality
		if diff < 0 {
			diff = -diff
		}
		if diff > 0.01 {
			newSaliency := o.Saliency*0.7 + newCentrality*0.3
			if newSaliency > 1.0 {
				newSaliency = 1.0
			}
			if err := t.store.Update(o.ID, map[string]any{
				"project_centrality": newCentrality,
				"saliency":           newSaliency,
				"updated_at":         timeNowMs(),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// unixDay — TS new Date(x).toISOString().slice(0, 10).
func unixDay(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02")
}

// unixDayStart — TS new Date(dayString).getTime() (UTC midnight).
func unixDayStart(day string) int64 {
	t, err := time.ParseInLocation("2006-01-02", day, time.UTC)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}
