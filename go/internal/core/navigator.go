// navigator.go — port of src/core/navigator.ts (MemoryNavigator, v0.5).
//
// Free-text structural/rationale question answering for projects: routes
// natural-language questions to the topology/growth/rationale engines.
// New Go surface (CLI `navigate`); TS exposes it only as a core method.
package core

import (
	"fmt"
	"regexp"
	"strings"
)

// NavigatorResult — TS NavigatorResult.
type NavigatorResult struct {
	Query         string `json:"query"`
	MatchedIntent string `json:"matched_intent"`
	Project       string `json:"project"`
	Answer        string `json:"answer"`
	Data          any    `json:"data,omitempty"`
}

// MemoryNavigator — TS class port.
type MemoryNavigator struct {
	store    Store
	topology *ProjectTopology
}

func NewMemoryNavigator(store Store, topology *ProjectTopology) *MemoryNavigator {
	return &MemoryNavigator{store: store, topology: topology}
}

// Intent patterns — TS tests them against the lowercased, trimmed question.
var (
	navIntentMainTopics = regexp.MustCompile(`^(what.*main|main.*topic|central.*topic|principal.*topic)`)
	navIntentMissing    = regexp.MustCompile(`^(what.*missing|missing|knowledge gap|gap)`)
	navIntentEvolved    = regexp.MustCompile(`^(how.*evolv|evolution|growth|over time|timeline)`)
	navIntentWhy        = regexp.MustCompile(`^(why|rationale|reason)`)
	navIntentUnsure     = regexp.MustCompile(`^(what.*unsure|uncertain|low confidence|contradiction|conflict)`)
)

// routeIntent — TS routeIntent.
func (n *MemoryNavigator) routeIntent(question string) string {
	q := strings.ToLower(strings.TrimSpace(question))
	switch {
	case navIntentMainTopics.MatchString(q):
		return "main topics"
	case navIntentMissing.MatchString(q):
		return "missing"
	case navIntentEvolved.MatchString(q):
		return "evolved"
	case navIntentWhy.MatchString(q):
		return "why"
	case navIntentUnsure.MatchString(q):
		return "unsure"
	default:
		return "general"
	}
}

// NavigateOpts — TS ask() opts.
type NavigateOpts struct {
	Target  string // optional obs id for "why?" — trace this observation's rationale
	Refresh bool
}

// Ask — TS ask(): MCP entry point.
func (n *MemoryNavigator) Ask(project, question string, opts NavigateOpts) (*NavigatorResult, error) {
	intent := n.routeIntent(question)
	switch intent {
	case "main topics":
		return n.mainTopics(project, question, opts.Refresh)
	case "missing":
		return n.missing(project, question, opts.Refresh)
	case "evolved":
		return n.evolved(project, question, opts.Refresh)
	case "why":
		return n.why(project, question, opts.Target)
	case "unsure":
		return n.unsure(project, question, opts.Refresh)
	default:
		return n.general(project, question)
	}
}

// mainTopics — TS _mainTopics.
func (n *MemoryNavigator) mainTopics(project, question string, refresh bool) (*NavigatorResult, error) {
	topology, err := n.topology.ComputeWithRelations(project, refresh)
	if err != nil {
		return nil, err
	}
	topics := topology.Topics
	if len(topics) > 10 {
		topics = topics[:10]
	}
	parts := make([]string, 0, len(topics))
	for _, t := range topics {
		if topology.UsesFrequencyFallback {
			parts = append(parts, fmt.Sprintf("\"%s\" (%.1f%%, n=%d)", t.Room, t.Frequency*100, t.ObsCount))
		} else {
			parts = append(parts, fmt.Sprintf("\"%s\" (%.3f, n=%d)", t.Room, t.Centrality, t.ObsCount))
		}
	}
	var answer string
	if topology.UsesFrequencyFallback {
		answer = fmt.Sprintf("Top topics by frequency (PageRank fallback — fewer than 20 cross-room relations): %s.",
			strings.Join(parts, ", "))
	} else {
		answer = fmt.Sprintf("Top topics by room-level PageRank: %s.", strings.Join(parts, ", "))
	}
	return &NavigatorResult{
		Query: question, MatchedIntent: "main topics", Project: project,
		Answer: answer, Data: topics,
	}, nil
}

// missingData — TS _missing data payload.
type missingData struct {
	KnowledgeGaps         []KnowledgeGap   `json:"knowledge_gaps"`
	SuggestedTopics       []SuggestedTopic `json:"suggested_topics"`
	OrphanedObservations  int              `json:"orphaned_observations"`
	ContradictionClusters int              `json:"contradiction_clusters"`
}

// missing — TS _missing.
func (n *MemoryNavigator) missing(project, question string, refresh bool) (*NavigatorResult, error) {
	topology, err := n.topology.ComputeWithRelations(project, refresh)
	if err != nil {
		return nil, err
	}
	data := missingData{
		KnowledgeGaps:         topology.KnowledgeGaps,
		SuggestedTopics:       topology.SuggestedTopics,
		OrphanedObservations:  len(topology.Orphaned),
		ContradictionClusters: len(topology.ContradictionClusters),
	}
	var answer string
	if len(topology.KnowledgeGaps) == 0 && len(topology.SuggestedTopics) == 0 {
		answer = "No missing topics detected. All rooms have sufficient coverage (>= 3 observations)."
	} else {
		answer = fmt.Sprintf("%d sparse room(s); %d suggested topic(s); %d orphaned observation(s).",
			len(topology.KnowledgeGaps), len(topology.SuggestedTopics), len(topology.Orphaned))
	}
	return &NavigatorResult{
		Query: question, MatchedIntent: "missing", Project: project,
		Answer: answer, Data: data,
	}, nil
}

// evolvedData — TS _evolved data payload.
type evolvedData struct {
	KnowledgeGrowth   []GrowthDay      `json:"knowledge_growth"`
	TopicEvolution    []TopicEvolution `json:"topic_evolution"`
	StaleBeliefs      []StaleBelief    `json:"stale_beliefs"`
	TotalObservations int              `json:"total_observations"`
	TotalBeliefs      int              `json:"total_beliefs"`
}

// evolved — TS _evolved.
func (n *MemoryNavigator) evolved(project, question string, refresh bool) (*NavigatorResult, error) {
	growth, err := n.topology.ComputeGrowthWithBeliefs(project, refresh)
	if err != nil {
		return nil, err
	}
	totalObsLast30 := 0
	for _, d := range growth.KnowledgeGrowth {
		totalObsLast30 += d.ObsCount
	}
	data := evolvedData{
		KnowledgeGrowth:   growth.KnowledgeGrowth,
		TopicEvolution:    growth.TopicEvolution,
		StaleBeliefs:      growth.StaleBeliefs,
		TotalObservations: growth.TotalObservations,
		TotalBeliefs:      growth.TotalBeliefs,
	}
	answer := fmt.Sprintf("%d observations, %d beliefs, %d new in last 30 days. %d stale belief(s).",
		growth.TotalObservations, growth.TotalBeliefs, totalObsLast30, len(growth.StaleBeliefs))
	return &NavigatorResult{
		Query: question, MatchedIntent: "evolved", Project: project,
		Answer: answer, Data: data,
	}, nil
}

// WhyChainEntry — TS _why chain element.
type WhyChainEntry struct {
	Observation        WhyChainObs `json:"observation"`
	RelationProvenance string      `json:"relation_provenance"`
	RelationConfidence float64     `json:"relation_confidence"`
	Depth              int         `json:"depth"`
}

type WhyChainObs struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
	Type    string `json:"type"`
}

// WhyData — TS _why data payload.
type WhyData struct {
	Target                  *WhyTarget      `json:"target,omitempty"`
	Chain                   []WhyChainEntry `json:"chain"`
	TargetObsID             string          `json:"target_obs_id,omitempty"`
	RationaleCoverage       float64         `json:"rationale_coverage,omitempty"`
	LowConfidenceEdgesCount int             `json:"low_confidence_edges_count,omitempty"`
}

type WhyTarget struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// why — TS _why: no target → project-wide rationale coverage; with target →
// BFS over incoming rationale_for edges (depth cap 5).
func (n *MemoryNavigator) why(project, question, targetObsID string) (*NavigatorResult, error) {
	if targetObsID == "" {
		topology, err := n.topology.ComputeWithRelations(project, false)
		if err != nil {
			return nil, err
		}
		answer := fmt.Sprintf("Rationale coverage: %.1f%% of beliefs have explicit rationale chains.",
			topology.RationaleCoverage*100)
		return &NavigatorResult{
			Query: question, MatchedIntent: "why", Project: project,
			Answer: answer,
			Data: WhyData{
				RationaleCoverage:       topology.RationaleCoverage,
				LowConfidenceEdgesCount: len(topology.LowConfidenceEdges),
			},
		}, nil
	}

	target, ok, err := n.store.GetByID(targetObsID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &NavigatorResult{
			Query: question, MatchedIntent: "why", Project: project,
			Answer: fmt.Sprintf("Observation %s not found.", targetObsID),
			Data:   WhyData{TargetObsID: targetObsID},
		}, nil
	}

	chain := []WhyChainEntry{}
	visited := map[string]bool{}
	type queueItem struct {
		id    string
		depth int
	}
	queue := []queueItem{{id: targetObsID, depth: 0}}
	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		if visited[item.id] || item.depth > 5 {
			continue
		}
		visited[item.id] = true

		rels, err := n.store.GetRelations(item.id)
		if err != nil {
			return nil, err
		}
		for _, rel := range rels {
			if rel.Type != "rationale_for" {
				continue
			}
			reasonID := rel.SourceID
			if reasonID == item.id {
				reasonID = rel.TargetID
			}
			reasonObs, ok, err := n.store.GetByID(reasonID)
			if err != nil {
				return nil, err
			}
			if ok && reasonObs.DeletedAt == nil {
				provenance := rel.Provenance
				if provenance == "" {
					provenance = "INFERRED"
				}
				confidence := rel.Confidence
				if !rel.ConfSet {
					confidence = rel.Strength
				}
				content := reasonObs.Content
				if len(content) > 200 {
					content = content[:200]
				}
				chain = append(chain, WhyChainEntry{
					Observation: WhyChainObs{
						ID: reasonObs.ID, Title: reasonObs.Title,
						Content: content, Type: reasonObs.Type,
					},
					RelationProvenance: provenance,
					RelationConfidence: confidence,
					Depth:              item.depth + 1,
				})
				queue = append(queue, queueItem{id: reasonID, depth: item.depth + 1})
			}
		}
	}

	var answer string
	if len(chain) == 0 {
		answer = fmt.Sprintf("No rationale_for edges found for observation %q.", target.Title)
	} else {
		parts := make([]string, 0, len(chain))
		for _, c := range chain {
			parts = append(parts, fmt.Sprintf("\"%s\" (%s, c=%.2f)",
				c.Observation.Title, c.RelationProvenance, c.RelationConfidence))
		}
		answer = fmt.Sprintf("Traced %d rationale edge(s) for %q: %s.",
			len(chain), target.Title, strings.Join(parts, " → "))
	}

	return &NavigatorResult{
		Query: question, MatchedIntent: "why", Project: project,
		Answer: answer,
		Data: WhyData{
			Target: &WhyTarget{ID: target.ID, Title: target.Title},
			Chain:  chain,
		},
	}, nil
}

// unsureData — TS _unsure data payload.
type unsureData struct {
	LowConfidenceEdges    []LowConfidenceEdge          `json:"low_confidence_edges"`
	AmbiguousCount        int                          `json:"ambiguous_count"`
	RationaleCoverage     float64                      `json:"rationale_coverage"`
	ContradictionClusters []ContradictionClusterResult `json:"contradiction_clusters"`
}

// unsure — TS _unsure.
func (n *MemoryNavigator) unsure(project, question string, refresh bool) (*NavigatorResult, error) {
	topology, err := n.topology.ComputeWithRelations(project, refresh)
	if err != nil {
		return nil, err
	}
	lowConf := topology.LowConfidenceEdges
	if len(lowConf) > 20 {
		lowConf = lowConf[:20]
	}
	ambiguousCount := 0
	for _, e := range lowConf {
		if e.Provenance == "AMBIGUOUS" {
			ambiguousCount++
		}
	}
	data := unsureData{
		LowConfidenceEdges:    lowConf,
		AmbiguousCount:        ambiguousCount,
		RationaleCoverage:     topology.RationaleCoverage,
		ContradictionClusters: topology.ContradictionClusters,
	}
	answer := fmt.Sprintf("%d low-confidence edge(s) (%d AMBIGUOUS); %d contradiction cluster(s); rationale coverage %.1f%%.",
		len(lowConf), ambiguousCount, len(topology.ContradictionClusters), topology.RationaleCoverage*100)
	return &NavigatorResult{
		Query: question, MatchedIntent: "unsure", Project: project,
		Answer: answer, Data: data,
	}, nil
}

// general — TS _general fallback.
func (n *MemoryNavigator) general(project, question string) (*NavigatorResult, error) {
	topology, err := n.topology.ComputeWithRelations(project, false)
	if err != nil {
		return nil, err
	}
	answer := fmt.Sprintf("Project %q has %d observations across %d rooms. Try asking: \"what are the main topics?\", \"what's missing?\", \"how has this evolved?\", \"why?\", or \"what are we unsure about?\".",
		project, topology.TotalObservations, topology.TotalRooms)
	return &NavigatorResult{
		Query: question, MatchedIntent: "general", Project: project,
		Answer: answer,
		Data: map[string]any{
			"total_observations": topology.TotalObservations,
			"total_rooms":        topology.TotalRooms,
		},
	}, nil
}
