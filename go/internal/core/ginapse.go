// Package core — port of src/core/ginapse.ts (GinapseCore).
//
// Parity notes:
//   - TS async work runs through the scheduler; in this port Scheduled tasks
//     execute inline & synchronously (observable equivalent given the runner's
//     quietMs gaps).
//   - All error messages replicate `String(err)` shapes fed into the
//     MCP errorResult wrapper.
//   - inputs arrive zod-parsed (parsed structs, defaults applied, unknown
//     keys stripped).
package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"ginapse-go/internal/decision"
	"ginapse-go/internal/workingmem"
)

const ROLLING_WINDOW_MS = 60 * 60 * 1000 // 1 hour dedup window

type GinapseCore struct {
	store    Store
	vectors  Vectors
	embedder Embedder

	scheduler      Scheduler
	reranker       Reranker
	consolidator   *ConsolidationPipeline
	reconstructor  *EpisodeReconstructor
	graphRetriever *GraphRetriever
	compaction     *ProjectCompaction

	topology   *ProjectTopology
	enrichment *GraphEnrichmentPipeline
	navigator  *MemoryNavigator

	workingMemory  WorkingMemoryPort
	intentAnalyzer IntentAnalyzer

	decisionEngine decision.Engine
}

// WorkingMemoryPort — TS IWorkingMemory (working-memory.ts), aliased from
// the workingmem implementation package to mirror the TS interface
// placement in core. Like TS, the core holds it but the tool surface never
// calls it — session-scoped KV wired for Fase 5+ consumers.
type WorkingMemoryPort = workingmem.IWorkingMemory

// NewGinapseCore — TS constructor takes an optional IWorkingMemory as 5th
// parameter; the variadic mirrors that (nil → none, fixture mode passes
// nothing).
// SetReranker — habilita el rerank cross-encoder en el hybrid (post-RRF).
func (c *GinapseCore) SetReranker(r Reranker) { c.reranker = r }

func NewGinapseCore(store Store, vectors Vectors, embedder Embedder, scheduler Scheduler, workingMemory ...WorkingMemoryPort) *GinapseCore {
	c := &GinapseCore{
		store:          store,
		vectors:        vectors,
		embedder:       embedder,
		scheduler:      scheduler,
		consolidator:   NewConsolidationPipeline(store, vectors, embedder),
		reconstructor:  NewEpisodeReconstructor(store, vectors),
		graphRetriever: &GraphRetriever{Store: store, Vectors: vectors, Embedder: embedder},
		compaction:     NewProjectCompaction(store, vectors, embedder),
		intentAnalyzer: IntentAnalyzer{},
	}
	c.topology = NewProjectTopology(store)
	c.enrichment = NewGraphEnrichmentPipeline(store, vectors, embedder, c.topology)
	c.navigator = NewMemoryNavigator(store, c.topology)
	// Fase 7: decision engine defaults to the local heuristic (guardrail 2);
	// the CLI may swap in Jev via SetDecisionEngine when GINAPSE_DECISIONS=jev.
	c.decisionEngine = decision.HeuristicDecisionEngine{}
	if len(workingMemory) > 0 {
		c.workingMemory = workingMemory[0]
	}
	return c
}

// WorkingMemory — the injected working memory (nil if none).
func (c *GinapseCore) WorkingMemory() WorkingMemoryPort { return c.workingMemory }

// Store/Vectors/Embedder — accessors for the Fase 5 CLI (sync builds its
// Syncable over the same prod wiring).
func (c *GinapseCore) Store() Store       { return c.store }
func (c *GinapseCore) Vectors() Vectors   { return c.vectors }
func (c *GinapseCore) Embedder() Embedder { return c.embedder }

// MaybeCompactProject — CLI/REST entry to the compaction pipeline (TS
// instantiates ProjectCompaction but never exposes a caller; Go gives it
// life as a documented extension).
func (c *GinapseCore) MaybeCompactProject(project string, opts CompactionOptions) (*CompactionResult, error) {
	return c.compaction.MaybeCompact(project, opts)
}

// CompactProject — forced compaction, ignoring the threshold.
func (c *GinapseCore) CompactProject(project string, opts CompactionOptions) (CompactionResult, error) {
	return c.compaction.CompactProject(project, opts)
}

// scoreResultItem — the shared search-item carrier.
type scoreResultItem struct {
	obs             Observation
	score           float64
	sources         []string
	relationContext string
	priority        float64
}

// ────────────────────────────────────────────
// 1. mem_save
// ────────────────────────────────────────────

type SaveResultWithConflicts = SaveResult

func (c *GinapseCore) MemSave(input MemSaveInput) (SaveResult, error) {
	// Layer 1: strip private tags before storage.
	input.Content = StripPrivate(input.Content)
	if input.Verbatim != nil && *input.Verbatim != "" { // falsy "" → undefined
		v := StripPrivate(*input.Verbatim)
		input.Verbatim = &v
	} else {
		input.Verbatim = nil
	}
	if input.PromptContext != nil && *input.PromptContext != "" {
		p := StripPrivate(*input.PromptContext)
		input.PromptContext = &p
	} else {
		input.PromptContext = nil
	}

	now := timeNowMs()
	id := GenerateID()
	room := BuildRoom(optString(input.TopicKey))                                 // "" == null
	hash := HashObservation(input.Title, input.Type, input.Content, input.Scope) // ── Topic key upsert ──────────────────────
	if input.TopicKey != nil && *input.TopicKey != "" {
		existing, ok, err := c.store.FindByTopicKey(*input.TopicKey, input.Project, orDefault(input.Scope, "project"))
		if err != nil {
			return SaveResult{}, err
		}
		if ok {
			upd := MemUpdateInput{
				ID:          existing.ID,
				Title:       &input.Title,
				Content:     &input.Content,
				Verbatim:    input.Verbatim,
				VerbatimSet: true, // TS: verbatim passed explicitly in the upsert call
				Type:        &input.Type,
			}
			return c.MemUpdate(upd)
		}
	}

	// ── Rolling dedup ─────────────────────────
	dupe, ok, err := c.store.FindByHash(hash, input.Project, now-ROLLING_WINDOW_MS)
	if err != nil {
		return SaveResult{}, err
	}
	if ok {
		if err := c.store.Update(dupe.ID, map[string]any{
			"duplicate_count": dupe.DuplicateCnt + 1,
			"last_seen_at":    now,
			"updated_at":      now,
		}); err != nil {
			return SaveResult{}, err
		}
		return SaveResult{ID: dupe.ID, Status: "duplicate"}, nil
	}

	// ── Persist ───────────────────────────────
	obs := Observation{
		ID:            id,
		Title:         input.Title,
		Type:          input.Type,
		Content:       input.Content,
		Verbatim:      input.Verbatim, // ?? null
		TopicKey:      input.TopicKey, // ?? null
		Scope:         orDefault(input.Scope, "project"),
		Project:       input.Project,
		Room:          strPtrOrNil(room),
		SessionID:     input.SessionID,
		Agent:         input.Agent, // ?? null
		PromptContext: input.PromptContext,
		Privacy:       orDefault(input.Privacy, "public"),
		ContentHash:   hash,
		Strength:      1.0,
		AccessCount:   0,
		LastAccessed:  now,
		ArchivedAt:    nil,
		SupersededBy:  nil,
		DuplicateCnt:  0,
		RevisionCnt:   0,
		LastSeenAt:    nil,
		DeletedAt:     nil,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	result, err := c.store.Save(obs)
	if err != nil {
		return SaveResult{}, err
	}

	// ── Async: embed + index + detect relations ─
	c.scheduler.Schedule(func() error {
		embedObs := obs // Layer 2: never embed private content
		embedObs.Content = StripPrivate(obs.Content)
		embedObs.Verbatim = nil
		if obs.Verbatim != nil {
			v := StripPrivate(*obs.Verbatim)
			embedObs.Verbatim = &v
		}
		embedObs.PromptContext = nil // never embed prompt context

		embs, err := c.embedder.Embed(&embedObs)
		if err != nil {
			return err
		}
		if err := c.vectors.Insert(id, embs); err != nil {
			return err
		}
		return c.detectRelations(obs, embs.Drawer)
	})

	// (v0.5 rationale flow — MemSaveSchema has no rationale/extract_rationale
	// fields; zod strips → sanitized.rationale undefined and
	// extract_rationale !== true → no scheduled task, as in TS.)

	return result, nil
}

// ────────────────────────────────────────────
// 2. mem_update
// ────────────────────────────────────────────

func (c *GinapseCore) MemUpdate(input MemUpdateInput) (SaveResult, error) {
	// patch = {...input, updated_at: Date.now()} — zod-parsed keys only.
	patch := map[string]any{"id": input.ID} // TS spreads input (id included)
	if input.Title != nil {
		patch["title"] = *input.Title
	}
	if input.Content != nil {
		patch["content"] = *input.Content
	}
	// TS: upsert passes `verbatim: sanitized.verbatim` explicitly (undefined)
	// → key present in the spread patch → bound as NULL by better-sqlite3.
	// A direct mem_update omits the key entirely → verbatim untouched.
	if input.VerbatimSet || input.Verbatim != nil {
		patch["verbatim"] = input.Verbatim // nil → NULL (TS undefined binding)
	}
	if input.Type != nil {
		patch["type"] = string(*input.Type)
	}
	patch["updated_at"] = timeNowMs()

	existing, ok, err := c.store.GetByID(input.ID)
	if err != nil {
		return SaveResult{}, err
	}
	if !ok {
		return SaveResult{}, toCompatErr(fmt.Sprintf("Error: Observation %s not found", input.ID))
	}

	patch["revision_count"] = existing.RevisionCnt + 1

	if err := c.store.Update(input.ID, patch); err != nil {
		return SaveResult{}, err
	}

	// Re-embed on content change
	if (input.Content != nil && *input.Content != "") || (input.Verbatim != nil && *input.Verbatim != "") {
		c.scheduler.Schedule(func() error {
			updated, ok, err := c.store.GetByID(input.ID)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			embs, err := c.embedder.Embed(&updated)
			if err != nil {
				return err
			}
			return c.vectors.Insert(input.ID, embs)
		})
	}

	return SaveResult{ID: input.ID, Status: "updated"}, nil
}

// ────────────────────────────────────────────
// 3. mem_delete
// ────────────────────────────────────────────

func (c *GinapseCore) MemDelete(id string, hard bool) error {
	if err := c.store.Delete(id, hard); err != nil {
		return err
	}
	if hard {
		return c.vectors.Delete([]string{id})
	}
	return nil
}

// ────────────────────────────────────────────
// 4. mem_search — hybrid v4 + optional episode
// ────────────────────────────────────────────

func (c *GinapseCore) MemSearch(input MemSearchInput) (any, error) {
	intents := c.intentAnalyzer.Analyze(input.Query)
	useMultiIntent := len(intents) > 1 || intents[0].Type != "factual"
	var results []scoreResultItem
	var err error
	if useMultiIntent {
		results, err = c.searchIntents(input, intents)
	} else {
		results, err = c.searchSingleQuery(input.Query, input)
	}
	if err != nil {
		return nil, err
	}

	// Reinforce retrieved memories (spaced repetition), log search
	c.scheduler.Schedule(func() error {
		seenTypes := map[string]bool{}
		var types []string
		for _, r := range results {
			if err := c.store.Reinforce(r.obs.ID); err != nil {
				return err
			}
			if !seenTypes[r.obs.Type] {
				seenTypes[r.obs.Type] = true
				types = append(types, r.obs.Type)
			}
		}
		if input.Project != nil {
			return c.store.LogSearch(input.Query, *input.Project, orEmptyStrings(types))
		}
		return nil
	})

	// v0.7: room-scoped post-filter (OpenViking directory-scoped search)
	roomFiltered := results
	if input.Room != nil {
		roomFiltered = []scoreResultItem{}
		for _, r := range results {
			if r.obs.Room != nil && *r.obs.Room == *input.Room {
				roomFiltered = append(roomFiltered, r)
			}
		}
	}

	compact := []CompactResult{}
	for _, r := range roomFiltered {
		compact = append(compact, c.formatCompact(r.obs, orDefault(input.Detail, "L1"), formatOpts{
			score: r.score, relationContext: r.relationContext,
		}))
	}

	// v0.3: expand to Episode if requested
	if input.ExpandEpisode && len(roomFiltered) > 0 {
		return c.reconstructor.Reconstruct(roomFiltered[0].obs, EpisodeOpts{})
	}

	return compact, nil
}

// MemSearchFlat — v0.3 episodic retrieval (flat hybrid, no episode), v0.7 room filter.
func (c *GinapseCore) MemSearchFlat(input MemSearchInput) ([]CompactResult, error) {
	queryEmbedding, err := c.embedder.EmbedQuery(input.Query, map[string]any{"level": "drawer"})
	if err != nil {
		return nil, err
	}
	scored, err := HybridV4(HybridV4Input{
		Query: input.Query, QueryEmbedding: queryEmbedding, Project: input.Project,
		Store: c.store, Vectors: c.vectors, Now: timeNowMs, Limit: int(orDefaultInt64(input.Limit, 10)),
		Room: input.Room, Agent: input.Agent, TopicKey: input.TopicKey,
		Reranker: c.reranker, RerankTopN: rerankTopNEnv(),
	})
	if err != nil {
		return nil, err
	}
	out := []CompactResult{}
	for _, r := range scored {
		if input.Room != nil && (r.Obs.Room == nil || *r.Obs.Room != *input.Room) {
			continue
		}
		cr := c.formatCompact(r.Obs, orDefault(input.Detail, "L1"), formatOpts{score: r.Score})
		if r.Obs.ParentID != nil {
			// Fase 12 — citation: a chunk hit points at its parent document.
			cr.Sources = append(append([]string{}, r.Sources...), "parent:"+*r.Obs.ParentID)
		}
		out = append(out, cr)
	}
	return out, nil
}

func orEmptyStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// ────────────────────────────────────────────
// helper: searchSingleQuery / searchIntents
// ────────────────────────────────────────────

var GRAPH_RETRIEVAL_ENABLED = func() bool { return true }() // env default: true

func (c *GinapseCore) searchSingleQuery(query string, input MemSearchInput) ([]scoreResultItem, error) {
	if GRAPH_RETRIEVAL_ENABLED {
		limit := input.Limit
		if limit == 0 {
			limit = 10
		}
		graphResults, err := c.graphRetriever.Retrieve(query, GraphRetrieveOpts{
			Project: input.Project, TopK: int(limit), HasTopK: true, // topK passed → override default 8
		})
		if err != nil {
			return nil, err
		}
		out := []scoreResultItem{}
		for _, r := range graphResults {
			out = append(out, scoreResultItem{
				obs: r.Obs, score: r.Score, sources: r.Sources, relationContext: r.RelationContext,
			})
		}
		return out, nil
	}

	queryEmbedding, err := c.embedder.EmbedQuery(query, map[string]any{"level": "drawer"})
	if err != nil {
		return nil, err
	}
	return hybridResultsToItems(HybridV4(HybridV4Input{
		Query: query, QueryEmbedding: queryEmbedding, Project: input.Project,
		Store: c.store, Vectors: c.vectors, Limit: int(orDefaultInt64(input.Limit, 10)),
		Room: input.Room, Agent: input.Agent, TopicKey: input.TopicKey,
	}))
}

func orDefaultInt64(v int64, def int64) int64 {
	if v == 0 {
		return def
	}
	return v
}

// rerankTopNEnv — GINAPSE_RERANK_TOPN (default 50). El bench lo sube a k para
// que el cross-encoder reordene todos los candidatos, no solo el top-50.
func rerankTopNEnv() int {
	v := strings.TrimSpace(os.Getenv("GINAPSE_RERANK_TOPN"))
	if v == "" {
		return 50
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 50
	}
	return n
}

func hybridResultsToItems(scored []ScoredResult, err error) ([]scoreResultItem, error) {
	if err != nil {
		return nil, err
	}
	out := []scoreResultItem{}
	for _, r := range scored {
		out = append(out, scoreResultItem{obs: r.Obs, score: r.Score, sources: r.Sources})
	}
	return out, nil
}

func (c *GinapseCore) searchIntents(input MemSearchInput, intents []RetrievalIntent) ([]scoreResultItem, error) {
	perIntent := int64(2)
	if int64(math.Ceil(float64(orDefaultInt64(input.Limit, 10))/math.Max(1, float64(len(intents))))) > perIntent {
		perIntent = int64(math.Ceil(float64(orDefaultInt64(input.Limit, 10)) / math.Max(1, float64(len(intents)))))
	}

	var buckets [][]scoreResultItem
	for _, intent := range intents {
		items, err := c.dispatchIntent(intent, input, perIntent)
		if err != nil {
			return nil, err
		}
		for i := range items {
			items[i].priority = intent.Priority
		}
		buckets = append(buckets, items)
	}

	seen := map[string]scoreResultItem{}
	var order []string
	for _, bucket := range buckets {
		for _, item := range bucket {
			existing, ok := seen[item.obs.ID]
			if !ok || item.score > existing.score {
				if !ok {
					order = append(order, item.obs.ID)
				}
				seen[item.obs.ID] = item
			}
		}
	}

	// Re-rank by composite: semantic (score) + intent_priority + recency
	now := timeNowMs()
	entries := make([]scoreResultItem, 0, len(order))
	for _, id := range order {
		entries = append(entries, seen[id])
	}
	recencyScore := func(o Observation) float64 {
		r := 1 - math.Min(1, float64(now-o.CreatedAt)/(30*24*60*60*1000))
		if r < 0 {
			return r
		}
		return r
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a := entries[i]
		b := entries[j]
		aScore := a.score*0.6 + recencyScore(a.obs)*0.4
		bScore := b.score*0.6 + recencyScore(b.obs)*0.4
		return bScore < aScore // comparator: (b.…) - (a.…)
	})
	limit := orDefaultInt64(input.Limit, 10)
	if int64(len(entries)) > limit {
		entries = entries[:limit]
	}
	return entries, nil
}

func (c *GinapseCore) dispatchIntent(intent RetrievalIntent, input MemSearchInput, perIntent int64) ([]scoreResultItem, error) {
	subInput := input
	subInput.Query = intent.Query
	subInput.Limit = perIntent
	subInput.ExpandEpisode = false

	if intent.Type == "temporal" {
		from := int64(float64(timeNowMs()) - 30*24*60*60*1000)
		project := "all"
		if input.Project != nil {
			project = *input.Project
		}
		recent, err := c.store.GetByTimeRange(project, from, timeNowMs())
		if err != nil {
			return nil, err
		}
		if int64(len(recent)) > perIntent {
			recent = recent[:perIntent]
		}
		out := []scoreResultItem{}
		for _, obs := range recent {
			out = append(out, scoreResultItem{obs: obs, score: 0.7, sources: []string{"temporal"}})
		}
		return out, nil
	}
	if intent.Type == "exploratory" {
		// TS: topology.compute(project) — ProjectTopology is not ported in
		// Fase 1 and no parity case dispatches an exploratory intent
		// (queries: "auth token", "redis session", "race crash", "*").
		return nil, toCompatErr("Error: exploratory intent is not available in the Go port")
	}
	return c.searchSingleQuery(intent.Query, subInput)
}

// ────────────────────────────────────────────
// 5. mem_get_observation — layer 3
// ────────────────────────────────────────────

func (c *GinapseCore) MemGetObservation(id string) (any, error) {
	obs, ok, err := c.store.GetByID(id)
	if err != nil {
		return nil, err
	}
	if ok {
		c.scheduler.Schedule(func() error { return c.store.Reinforce(id) })
	}
	if !ok {
		return nil, nil
	}
	return obs, nil // detail arg: dispatch passes string form → L0 → full row
}

// ────────────────────────────────────────────
// 6. mem_timeline — layer 2
// ────────────────────────────────────────────

func (c *GinapseCore) MemTimeline(obsID string) ([]CompactResult, error) {
	obs, ok, err := c.store.GetByID(obsID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, toCompatErr(fmt.Sprintf("Error: Observation %s not found", obsID))
	}
	timeline, err := c.store.Timeline(obs.SessionID)
	if err != nil {
		return nil, err
	}
	out := []CompactResult{}
	for _, o := range timeline {
		score := 0.5
		if o.ID == obsID {
			score = 1.0
		}
		out = append(out, c.formatCompact(o, "L1", formatOpts{score: score}))
	}
	return out, nil
}

// ────────────────────────────────────────────
// 7. mem_context
// ────────────────────────────────────────────

func (c *GinapseCore) MemContext(project string, limit int64, limitSet bool) ([]CompactResult, error) {
	resolvedLimit := limit
	if !limitSet {
		resolvedLimit = 20
	}
	observations, err := c.store.Context(project, resolvedLimit)
	if err != nil {
		return nil, err
	}
	out := []CompactResult{}
	for _, o := range observations {
		out = append(out, c.formatCompact(o, "L2", formatOpts{score: o.Strength}))
	}
	return out, nil
}

type formatOpts struct {
	score           float64
	relationContext string
}

func (c *GinapseCore) formatCompact(obs Observation, detail string, opts formatOpts) CompactResult {
	base := CompactResult{
		ID:        obs.ID,
		URI:       ObsURI(obs.ID),
		Title:     obs.Title,
		Type:      obs.Type,
		TopicKey:  obs.TopicKey,
		Room:      obs.Room,
		Project:   obs.Project,
		Detail:    detail,
		Score:     opts.score,
		Strength:  obs.Strength,
		CreatedAt: obs.CreatedAt,
		ParentID:  obs.ParentID,
	}

	if detail == "L0" {
		base.Content = optStr(obs.Content)
		if obs.Verbatim == nil {
			base.Verbatim = optNullableNull()
		} else {
			base.Verbatim = optNullableStr(*obs.Verbatim)
		}
		base.Excerpt = optStr(BuildExcerpt(obs.Content, 150))
	} else if detail == "L1" {
		base.Excerpt = optStr(BuildExcerpt(obs.Content, 150))
	}

	if opts.relationContext != "" {
		base.RelationContext = opts.relationContext
	}
	return base
}

// ────────────────────────────────────────────
// 8. mem_session_start
// ────────────────────────────────────────────

func (c *GinapseCore) MemSessionStart(project string, agent *string) (SessionStartResult, error) {
	now := timeNowMs()
	session := Session{
		ID:            GenerateID(),
		Project:       project,
		Agent:         agent,
		BeliefsFormed: "[]",
		StartedAt:     now,
	}
	if err := c.store.SaveSession(session); err != nil {
		return SessionStartResult{}, err
	}

	previousContext, err := c.MemContext(project, 15, true)
	if err != nil {
		return SessionStartResult{}, err
	}

	return SessionStartResult{SessionID: session.ID, PreviousContext: previousContext}, nil
}

// ────────────────────────────────────────────
// 9. mem_session_end — schedules consolidation
// ────────────────────────────────────────────

// MemSessionEndInput — object form of TS mem_session_end
// ({ session_id, compress?, keepRounds? }). The MCP surface passes only the
// string form (TS dispatch: core.mem_session_end(a.session_id) — the zod
// schema has no compress/keepRounds fields either); the object form exists
// for the core/REST/CLI surface, like TS.
type MemSessionEndInput struct {
	SessionID  string
	Compress   *bool
	KeepRounds *int64
}

func (c *GinapseCore) MemSessionEnd(sessionID string) error {
	return c.MemSessionEndObj(MemSessionEndInput{SessionID: sessionID})
}

func (c *GinapseCore) MemSessionEndObj(input MemSessionEndInput) error {
	id := input.SessionID
	if err := c.store.UpdateSession(id, map[string]any{"ended_at": timeNowMs()}); err != nil {
		return err
	}
	// v0.3: schedule consolidation
	session, ok, err := c.store.GetSession(id)
	if err != nil {
		return err
	}
	if ok {
		c.scheduler.Schedule(func() error {
			result, err := c.consolidator.Consolidate(session.Project, session.StartedAt)
			if err != nil {
				return err
			}
			if result.BeliefsFormed > 0 {
				return c.store.UpdateSession(id, map[string]any{"beliefs_formed": []any{}})
			}
			return nil
		})

		if input.Compress != nil && *input.Compress {
			c.scheduler.Schedule(func() error {
				if c.compaction == nil {
					return errors.New("ProjectCompaction not initialized")
				}
				_, err := c.compaction.CompactSession(id, CompactionOptions{KeepRounds: input.KeepRounds})
				return err
			})
		}
	}
	return nil
}

// MemPin — TS mem_pin: mark/unmark a memory as pinned (immune to archiving).
// The pinned column only exists in the prod wiring (EnsureProdSchema); on the
// bare local schema the UPDATE fails with "no such column: pinned" — exactly
// the TS local latent behavior. Not an MCP tool in either implementation.
func (c *GinapseCore) MemPin(id string, pinned bool, reason *string) error {
	_ = reason // TS: _reason unused
	return c.store.Update(id, map[string]any{"pinned": pinned})
}

// ────────────────────────────────────────────
// 10. mem_session_summary
// ────────────────────────────────────────────

func (c *GinapseCore) MemSessionSummary(input MemSessionSummaryInput) (SaveResult, error) {
	// TS spreads ALL fields unconditionally — keys with undefined values
	// still appear in the SET clause and bind NULL (verified against
	// better-sqlite3: undefined → NULL).
	patch := map[string]any{
		"summary":      input.Summary,
		"goal":         input.Goal,
		"discoveries":  input.Discoveries,
		"accomplished": input.Accomplished,
		"next_steps":   input.NextSteps,
		"files":        input.Files,
		"ended_at":     timeNowMs(),
	}

	if err := c.store.UpdateSession(input.SessionID, patch); err != nil {
		return SaveResult{}, err
	}

	// Also save as a searchable observation
	title := "Session summary: untitled"
	if input.Goal != nil {
		title = "Session summary: " + *input.Goal
	}
	return c.MemSave(MemSaveInput{
		Title:     title,
		Type:      "discovery",
		Content:   formatSessionSummary(input),
		TopicKey:  strPtr("session/" + input.SessionID),
		Project:   input.Project,
		SessionID: input.SessionID,
		Scope:     "project",
	})
}

// ────────────────────────────────────────────
// 11. mem_suggest_topic_key
// ────────────────────────────────────────────

var reSlug = regexp.MustCompile(`[^a-z0-9]+`)
var reSlugEdges = regexp.MustCompile(`^-|-$`)

func (c *GinapseCore) MemSuggestTopicKey(typ ObsType, title string) (string, error) {
	family := typ
	if f, ok := TopicFamilies[typ]; ok {
		family = f
	}
	slug := strings.ToLower(title)
	slug = reSlug.ReplaceAllString(slug, "-")
	slug = reSlugEdges.ReplaceAllString(slug, "")
	slug = utf16Slice0(slug, 50)
	return family + "/" + slug, nil
}

// ────────────────────────────────────────────
// 12. mem_judge — resolves conflicts
// ────────────────────────────────────────────

func (c *GinapseCore) MemJudge(input MemJudgeInput) error {
	// relation_type: MemJudgeSchema has no such field → zod leaves input
	// without it → core default "supersedes".
	relationType := "supersedes"

	// For supersedes, soft-delete the loser
	if relationType == "supersedes" {
		if err := c.store.Update(input.LoserID, map[string]any{"deleted_at": timeNowMs()}); err != nil {
			return err
		}
		if err := c.vectors.Delete([]string{input.LoserID}); err != nil {
			return err
		}
	}

	if err := c.store.SaveRelation(Relation{
		SourceID:   input.WinnerID,
		TargetID:   input.LoserID,
		Type:       relationType,
		Strength:   1.0,
		Evidence:   input.Reason,
		CreatedAt:  timeNowMs(),
		ProvSet:    true,
		Provenance: "USER",
		Confidence: 1.0,
		ConfSet:    true,
		Extractor:  strPtrOrNil("manual"),
	}); err != nil {
		return err
	}

	// For contradicts (unreachable with the stripped schema — kept for parity)
	if relationType == "contradicts" {
		winner, ok, err := c.store.GetByID(input.WinnerID)
		if err != nil {
			return err
		}
		if ok {
			if err := c.store.Update(winner.ID, map[string]any{
				"contradiction_count": 1, // column absent → would error in TS too
			}); err != nil {
				return err
			}
		}
		return c.decayBeliefConfidence(input.LoserID, input.WinnerID)
	}
	return nil
}

func (c *GinapseCore) decayBeliefConfidence(contradictedObsID, contradictingObsID string) error {
	contradicted, ok, err := c.store.GetByID(contradictedObsID)
	if err != nil {
		return err
	}
	project := ""
	if ok {
		project = contradicted.Project
	}
	allBeliefs, err := c.store.ListBeliefs(project, 0)
	if err != nil {
		return err
	}

	for _, belief := range allBeliefs {
		if !containsStr(belief.EvidenceIDs, contradictedObsID) {
			continue
		}
		// v0.5 — base decay 0.10, + rationale-aware extra -0.10
		decayAmount := 0.10
		supportingRationale, err := c.findSupportingRationale(contradictedObsID)
		if err != nil {
			return err
		}
		for _, r := range supportingRationale {
			if containsStr(r.contradictedBy, contradictingObsID) {
				decayAmount += 0.10
				break
			}
		}
		newConfidence := math.Max(0.10, belief.Confidence-decayAmount)
		contr := append(append([]string{}, belief.ContradictedBy...), contradictingObsID)
		if err := c.store.UpdateBelief(belief.ID, map[string]any{
			"confidence":      newConfidence,
			"contradicted_by": contr,
			"updated_at":      timeNowMs(),
		}); err != nil {
			return err
		}
	}
	return nil
}

type rationaleSupport struct {
	id             string
	contradictedBy []string
}

func (c *GinapseCore) findSupportingRationale(evidenceID string) ([]rationaleSupport, error) {
	incoming, err := c.store.GetRelations(evidenceID)
	if err != nil {
		return nil, err
	}
	var rationaleIDs []string
	for _, r := range incoming {
		if r.Type == "rationale_for" {
			if r.SourceID == evidenceID {
				rationaleIDs = append(rationaleIDs, r.TargetID)
			} else {
				rationaleIDs = append(rationaleIDs, r.SourceID)
			}
		}
	}
	result := []rationaleSupport{}
	for _, id := range rationaleIDs {
		obs, ok, err := c.store.GetByID(id)
		if err != nil {
			return nil, err
		}
		if ok && obs.DeletedAt == nil {
			obsRelations, err := c.store.GetRelations(id)
			if err != nil {
				return nil, err
			}
			var contradictedBy []string
			for _, r := range obsRelations {
				if r.Type == "contradicts" {
					if r.SourceID == id {
						contradictedBy = append(contradictedBy, r.TargetID)
					} else if r.TargetID == id {
						contradictedBy = append(contradictedBy, r.SourceID)
					}
				}
			}
			result = append(result, rationaleSupport{id: id, contradictedBy: contradictedBy})
		}
	}
	return result, nil
}

// ────────────────────────────────────────────
// 13. mem_compare
// ────────────────────────────────────────────

type CompareResult struct {
	Similarity map[string]float64 `json:"similarity"`
	DivergesIn string             `json:"diverges_in"`
}

func (c *GinapseCore) MemCompare(idA, idB string) (CompareResult, error) {
	obsA, okA, err := c.store.GetByID(idA)
	if err != nil {
		return CompareResult{}, err
	}
	obsB, okB, err := c.store.GetByID(idB)
	if err != nil {
		return CompareResult{}, err
	}
	if !okA || !okB {
		return CompareResult{}, toCompatErr("Error: One or both observations not found")
	}

	embA, err := c.embedder.Embed(&obsA)
	if err != nil {
		return CompareResult{}, err
	}
	embB, err := c.embedder.Embed(&obsB)
	if err != nil {
		return CompareResult{}, err
	}

	similarity := map[string]float64{
		"global":  CosineSim(embA.Root, embB.Root),
		"wing":    CosineSim(embA.Wing, embB.Wing),
		"room":    CosineSim(embA.Room, embB.Room),
		"content": CosineSim(embA.Drawer, embB.Drawer),
	}

	// Which level explains the most divergence — min entry (stable sort of
	// Object.entries — key order: global, wing, room, content)
	type kv struct {
		k string
		v float64
	}
	pairs := []kv{{"global", similarity["global"]}, {"wing", similarity["wing"]},
		{"room", similarity["room"]}, {"content", similarity["content"]}}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].v < pairs[j].v })
	divergesIn := pairs[0].k

	// Persist the verdict
	if err := c.store.SaveRelation(Relation{
		SourceID:   idA,
		TargetID:   idB,
		Type:       "related",
		Strength:   similarity["global"],
		Evidence:   "compared: diverges in " + divergesIn,
		CreatedAt:  timeNowMs(),
		ProvSet:    true,
		Provenance: "INFERRED",
		Confidence: math.Min(0.90, math.Max(0.70, similarity["global"])),
		ConfSet:    true,
		Extractor:  strPtrOrNil("compare"),
	}); err != nil {
		return CompareResult{}, err
	}

	return CompareResult{Similarity: similarity, DivergesIn: divergesIn}, nil
}

// ────────────────────────────────────────────
// 14. mem_related — BFS graph traversal
// ────────────────────────────────────────────

type GraphRelatedOpts struct {
	MaxDepth          int64
	MinStrength       float64
	Types             []string
	ExcludeAmbiguous  *bool
	AllowedProvenance []string
	MinConfidence     *float64
}

func (c *GinapseCore) MemRelated(id string, opts GraphRelatedOpts) ([]GraphNode, error) {
	visited := map[string]bool{}
	type qItem struct {
		id    string
		depth int64
	}
	queue := []qItem{{id, 0}}
	subgraph := []GraphNode{}

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if visited[current.id] || current.depth > opts.MaxDepth {
			continue
		}
		visited[current.id] = true

		obs, ok, err := c.store.GetByID(current.id)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}

		relations, err := c.store.GetRelations(current.id)
		if err != nil {
			return nil, err
		}
		filtered := []Relation{}
		for _, r := range relations {
			// v0.5 — effective edge weight
			conf := r.Confidence
			if !r.ConfSet {
				conf = r.Strength
			}
			if r.Strength*conf < opts.MinStrength {
				continue
			}
			if opts.Types != nil && !containsStr(opts.Types, r.Type) {
				continue
			}
			prov := r.Provenance
			if !r.ProvSet {
				prov = "INFERRED"
			}
			if opts.ExcludeAmbiguous != nil && *opts.ExcludeAmbiguous && prov == "AMBIGUOUS" {
				continue
			}
			if opts.AllowedProvenance != nil && !containsStr(opts.AllowedProvenance, prov) {
				continue
			}
			if opts.MinConfidence != nil && conf < *opts.MinConfidence {
				continue
			}
			filtered = append(filtered, r)
		}

		subgraph = append(subgraph, GraphNode{Obs: obs, Relations: filtered})

		for _, r := range filtered {
			queue = append(queue, qItem{id: r.TargetID, depth: current.depth + 1})
		}
	}

	return subgraph, nil
}

// ────────────────────────────────────────────
// 15. mem_capture_passive
// ────────────────────────────────────────────

func (c *GinapseCore) MemCapturePassive(title, text string, verbatim, typ *string, project, sessionID string) (SaveResult, error) {
	in := MemSaveInput{
		Title:     title,
		Type:      "discovery",
		Content:   text,
		Verbatim:  verbatim,
		Project:   project,
		SessionID: sessionID,
		Scope:     "project",
	}
	if typ != nil {
		in.Type = *typ
	}
	return c.MemSave(in)
}

// ────────────────────────────────────────────
// 16. mem_current_project
// ────────────────────────────────────────────

func (c *GinapseCore) MemCurrentProject(cwd string) (ProjectDetectResult, error) {
	name := DetectProjectName(cwd)
	if name == "" { // TS: .pop() ?? "unknown" — always truthy → confidence high
		name = "unknown"
	}
	return ProjectDetectResult{Project: name, Confidence: "high"}, nil
}

// ────────────────────────────────────────────
// 17. mem_stats
// ────────────────────────────────────────────

type StatsResult struct {
	StoreStats
	Embedder     string `json:"embedder"`
	EmbedderDims int64  `json:"embedder_dims"`
}

func (c *GinapseCore) MemStats(project *string) (StatsResult, error) {
	stats, err := c.store.Stats(project)
	if err != nil {
		return StatsResult{}, err
	}
	return StatsResult{StoreStats: stats, Embedder: c.embedder.ModelID(), EmbedderDims: c.embedder.Dims()}, nil
}

// ────────────────────────────────────────────
// v0.7 — ginapse:// URI scheme + OpenViking-inspired navigation
// (URI addressing, room-level L0/L1, scope resolution, planned search,
//  session export)
// ────────────────────────────────────────────

var ginapseURIRe = regexp.MustCompile(`^ginapse://([^/]+)(?:/(.*))?$`)

// MemResolveURI — resolve a ginapse:// URI to its entity.
func (c *GinapseCore) MemResolveURI(uri string) (map[string]any, error) {
	if uri == "ginapse://stats" {
		stats, err := c.MemStats(nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{"uri": uri, "kind": "stats", "stats": stats}, nil
	}
	if uri == "ginapse://health" {
		stats, err := c.MemStats(nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"uri": uri, "kind": "health",
			"health": map[string]any{
				"status": "ok", "observations": stats.TotalObservations,
				"embedder": stats.Embedder, "ts": timeNowMs(),
			},
		}, nil
	}

	m := ginapseURIRe.FindStringSubmatch(uri)
	if m == nil {
		return nil, toCompatErr(fmt.Sprintf("Error: Invalid URI: %s", uri))
	}
	kind := m[1]
	rest := m[2]

	switch kind {
	case "obs":
		obs, err := c.MemGetObservation(rest)
		if err != nil {
			return nil, err
		}
		return map[string]any{"uri": uri, "kind": "observation", "found": obs != nil, "observation": obs}, nil

	case "session":
		session, ok, err := c.store.GetSession(rest)
		if err != nil {
			return nil, err
		}
		if !ok {
			return map[string]any{"uri": uri, "kind": "session", "found": false, "session": nil, "observations": []CompactResult{}}, nil
		}
		timeline, err := c.store.Timeline(session.ID)
		if err != nil {
			return nil, err
		}
		obsList := []CompactResult{}
		for _, o := range timeline {
			obsList = append(obsList, c.formatCompact(o, "L2", formatOpts{score: o.Strength}))
		}
		return map[string]any{"uri": uri, "kind": "session", "found": true, "session": session, "observations": obsList}, nil

	case "project":
		parts := strings.Split(rest, "/")
		if len(parts) >= 3 && parts[1] == "room" {
			ov, err := c.MemRoomOverview(parts[0], ptr(strings.Join(parts[2:], "/")), "L1")
			if err != nil {
				return nil, err
			}
			b, err := json.Marshal(ov)
			if err != nil {
				return nil, err
			}
			mm := map[string]any{}
			if err := json.Unmarshal(b, &mm); err != nil {
				return nil, err
			}
			mm["uri"] = uri
			mm["kind"] = "room"
			return mm, nil
		}
		if len(parts) != 1 || parts[0] == "" {
			return nil, toCompatErr(fmt.Sprintf("Error: Invalid URI: %s", uri))
		}
		all, err := c.store.GetAll(rest, 1000)
		if err != nil {
			return nil, err
		}
		roomSet := map[string]bool{}
		unroomed := int64(0)
		for _, o := range all {
			if o.Room == nil {
				unroomed++
			} else {
				roomSet[*o.Room] = true
			}
		}
		rooms := make([]string, 0, len(roomSet))
		for r := range roomSet {
			rooms = append(rooms, r)
		}
		sort.Strings(rooms)
		return map[string]any{
			"uri": uri, "kind": "project", "project": rest,
			"observation_count": len(all), "room_count": len(rooms),
			"unroomed_count": unroomed, "rooms": rooms,
		}, nil
	}
	return nil, toCompatErr(fmt.Sprintf("Error: Invalid URI: %s", uri))
}

// MemRoomOverview — room-level L0 (abstract) / L1 (overview), OpenViking-style.
// Extractive and deterministic: no LLM call.
func (c *GinapseCore) MemRoomOverview(project string, room *string, detail string) (any, error) {
	all, err := c.store.GetAll(project, 1000)
	if err != nil {
		return nil, err
	}

	if room == nil {
		byRoom := map[string][]Observation{}
		var unroomed int64
		for _, o := range all {
			if o.Room == nil {
				unroomed++
				continue
			}
			byRoom[*o.Room] = append(byRoom[*o.Room], o)
		}
		names := make([]string, 0, len(byRoom))
		for name := range byRoom {
			names = append(names, name)
		}
		sort.Strings(names)
		rooms := []RoomSummary{}
		for _, name := range names {
			obs := byRoom[name]
			abstract, _ := roomAbstract(name, obs)
			rooms = append(rooms, RoomSummary{
				Room: name, URI: RoomURI(project, name),
				Abstract: abstract, ObservationCount: int64(len(obs)),
			})
		}
		return RoomListResult{
			Project: project, URI: ProjectURI(project),
			RoomCount: int64(len(rooms)), UnroomedCount: unroomed, Rooms: rooms,
		}, nil
	}

	roomObs := []Observation{}
	for _, o := range all {
		if o.Room != nil && *o.Room == *room {
			roomObs = append(roomObs, o)
		}
	}
	sort.Slice(roomObs, func(i, j int) bool {
		if roomObs[i].CreatedAt != roomObs[j].CreatedAt {
			return roomObs[i].CreatedAt < roomObs[j].CreatedAt
		}
		return roomObs[i].ID < roomObs[j].ID
	})
	abstract, overview := roomAbstract(*room, roomObs)
	obsList := []CompactResult{}
	for _, o := range roomObs {
		obsList = append(obsList, c.formatCompact(o, orDefault(detail, "L1"), formatOpts{score: o.Strength}))
	}
	return RoomOverviewResult{
		Project: project, Room: *room, URI: RoomURI(project, *room),
		Found: len(roomObs) > 0, Abstract: abstract, Overview: overview,
		ObservationCount: int64(len(roomObs)), Observations: obsList,
	}, nil
}

// roomAbstract — extractive L0 one-liner + L1 top-5 overview with URIs.
func roomAbstract(room string, obs []Observation) (string, string) {
	if len(obs) == 0 {
		return room + ": empty", ""
	}
	latest := obs[0]
	for _, o := range obs[1:] {
		if o.CreatedAt > latest.CreatedAt || (o.CreatedAt == latest.CreatedAt && o.ID > latest.ID) {
			latest = o
		}
	}
	plural := "s"
	if len(obs) == 1 {
		plural = ""
	}
	abstract := fmt.Sprintf("%s: %d observation%s; latest: %s", room, len(obs), plural, latest.Title)
	sorted := make([]Observation, len(obs))
	copy(sorted, obs)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Saliency != sorted[j].Saliency {
			return sorted[i].Saliency > sorted[j].Saliency
		}
		return sorted[i].ID < sorted[j].ID
	})
	top := sorted
	if len(top) > 5 {
		top = top[:5]
	}
	lines := make([]string, 0, len(top))
	for _, o := range top {
		lines = append(lines, fmt.Sprintf("- %s (%s) %s", o.Title, o.Type, ObsURI(o.ID)))
	}
	return abstract, strings.Join(lines, "\n")
}

var nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)

func tokenizeLower(s string) []string {
	parts := nonAlnumRe.Split(strings.ToLower(s), -1)
	out := []string{}
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ResolveRoomForQuery — TrieHI-light: match query tokens against room names
// before vector ranking. Deterministic: max token-overlap, ties → room asc.
func (c *GinapseCore) ResolveRoomForQuery(query, project string) (*string, error) {
	all, err := c.store.GetAll(project, 1000)
	if err != nil {
		return nil, err
	}
	roomSet := map[string]bool{}
	for _, o := range all {
		if o.Room != nil {
			roomSet[*o.Room] = true
		}
	}
	rooms := make([]string, 0, len(roomSet))
	for r := range roomSet {
		rooms = append(rooms, r)
	}
	sort.Strings(rooms)
	if len(rooms) == 0 {
		return nil, nil
	}
	qTokens := tokenizeLower(query)
	var best *string
	bestScore := 0
	for _, room := range rooms {
		rTokens := tokenizeLower(room)
		score := 0
		for _, t := range qTokens {
			for _, rt := range rTokens {
				if rt == t || strings.Contains(rt, t) || strings.Contains(t, rt) {
					score++
					break
				}
			}
		}
		if score > bestScore {
			bestScore = score
			r := room
			best = &r
		}
	}
	if bestScore > 0 {
		return best, nil
	}
	return nil, nil
}

// MemSearchPlanned — OpenViking `search` (planned) vs `find` (direct):
// round 1 scoped to the resolved room, escalates to project-wide when the
// scoped round returns too few results.
func (c *GinapseCore) MemSearchPlanned(input MemSearchInput) (SearchPlannedResult, error) {
	limit := orDefaultInt64(input.Limit, 10)
	var resolvedRoom *string
	if input.Room != nil {
		resolvedRoom = input.Room
	} else if input.Project != nil {
		r, err := c.ResolveRoomForQuery(input.Query, *input.Project)
		if err != nil {
			return SearchPlannedResult{}, err
		}
		resolvedRoom = r
	}

	rounds := []PlannedRound{}
	results := []CompactResult{}
	seen := map[string]bool{}

	runRound := func(room *string, scope string) error {
		in := input
		in.Limit = limit
		in.ExpandEpisode = false
		in.Room = room
		flat, err := c.MemSearchFlat(in)
		if err != nil {
			return err
		}
		top := 0.0
		if len(flat) > 0 {
			top = flat[0].Score
		}
		rounds = append(rounds, PlannedRound{Scope: scope, Room: room, Count: int64(len(flat)), TopScore: top})
		for _, r := range flat {
			if !seen[r.ID] {
				seen[r.ID] = true
				results = append(results, r)
			}
		}
		return nil
	}

	if resolvedRoom != nil {
		if err := runRound(resolvedRoom, "room"); err != nil {
			return SearchPlannedResult{}, err
		}
	}
	minNeeded := int64(3)
	if limit < 3 {
		minNeeded = limit
	}
	if int64(len(results)) < minNeeded {
		scope := "all"
		if input.Project != nil {
			scope = "project"
		}
		if err := runRound(nil, scope); err != nil {
			return SearchPlannedResult{}, err
		}
	}

	if int64(len(results)) > limit {
		results = results[:limit]
	}

	// Reinforce + log like MemSearch
	c.scheduler.Schedule(func() error {
		seenTypes := map[string]bool{}
		var types []string
		for _, r := range results {
			if err := c.store.Reinforce(r.ID); err != nil {
				return err
			}
			if !seenTypes[string(r.Type)] {
				seenTypes[string(r.Type)] = true
				types = append(types, string(r.Type))
			}
		}
		if input.Project != nil {
			return c.store.LogSearch(input.Query, *input.Project, orEmptyStrings(types))
		}
		return nil
	})

	return SearchPlannedResult{
		Query: input.Query, Project: input.Project, ResolvedRoom: resolvedRoom,
		Rounds: rounds, Results: results,
	}, nil
}

// MemSessionExport — session as an inspectable Markdown document
// (OpenViking "sessions become files you can read"), addressed by
// ginapse://session/<id>.
func (c *GinapseCore) MemSessionExport(sessionID string) (string, error) {
	session, ok, err := c.store.GetSession(sessionID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", toCompatErr(fmt.Sprintf("Error: Session %s not found", sessionID))
	}
	obs, err := c.store.Timeline(sessionID)
	if err != nil {
		return "", err
	}
	iso := func(ts int64) string {
		return time.UnixMilli(ts).UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	agent := "—"
	if session.Agent != nil {
		agent = *session.Agent
	}
	ended := "—"
	if session.EndedAt != nil {
		ended = iso(*session.EndedAt)
	}
	lines := []string{
		fmt.Sprintf("# Session %s", session.ID),
		"",
		fmt.Sprintf("- URI: %s", SessionURI(session.ID)),
		fmt.Sprintf("- Project: %s", session.Project),
		fmt.Sprintf("- Agent: %s", agent),
		fmt.Sprintf("- Started: %s", iso(session.StartedAt)),
		fmt.Sprintf("- Ended: %s", ended),
	}
	if session.Goal != nil {
		lines = append(lines, fmt.Sprintf("- Goal: %s", *session.Goal))
	}
	if session.Summary != nil {
		lines = append(lines, fmt.Sprintf("- Summary: %s", *session.Summary))
	}
	if session.Discoveries != nil {
		lines = append(lines, fmt.Sprintf("- Discoveries: %s", *session.Discoveries))
	}
	if session.Accomplished != nil {
		lines = append(lines, fmt.Sprintf("- Accomplished: %s", *session.Accomplished))
	}
	if session.NextSteps != nil {
		lines = append(lines, fmt.Sprintf("- Next steps: %s", *session.NextSteps))
	}
	if session.Files != nil {
		lines = append(lines, fmt.Sprintf("- Files: %s", *session.Files))
	}
	lines = append(lines, "", fmt.Sprintf("## Observations (%d)", len(obs)), "")
	for _, o := range obs {
		room := "—"
		if o.Room != nil {
			room = *o.Room
		}
		lines = append(lines,
			fmt.Sprintf("### %s (%s)", o.Title, o.Type),
			fmt.Sprintf("- URI: %s", ObsURI(o.ID)),
			fmt.Sprintf("- Created: %s", iso(o.CreatedAt)),
			fmt.Sprintf("- Room: %s", room),
			"",
			o.Content,
			"",
		)
	}
	return strings.Join(lines, "\n"), nil
}

func ptr(s string) *string { return &s }

// ────────────────────────────────────────────
// 18. mem_doctor
// ────────────────────────────────────────────

func (c *GinapseCore) MemDoctor(project string) (DoctorResult, error) {
	stats, err := c.store.Stats(&project)
	if err != nil {
		return DoctorResult{}, err
	}
	recent, err := c.store.Context(project, 1)
	if err != nil {
		return DoctorResult{}, err
	}

	issues := []string{}
	if stats.AvgStrength < 0.3 {
		issues = append(issues, "Many memories are weak — consider reviewing archived items")
	}
	if stats.TotalRelations == 0 && stats.TotalObservations > 10 {
		issues = append(issues, "No relations detected — graph layer inactive")
	}

	// v0.5 extension: vectors stored under legacy embedder dimensions (e.g.
	// 256d hash vectors after switching to 384d FastEmbed) silently degrade
	// recall. Only surfaces when the vector store implements StaleDimsProbe
	// (the fixture stub does not → fixture-mode output untouched).
	if probe, ok := c.vectors.(StaleDimsProbe); ok {
		staleIDs, err := probe.StaleDimsIDs(c.embedder.Dims())
		if err == nil && len(staleIDs) > 0 {
			issues = append(issues, fmt.Sprintf("%d vector(s) use legacy dimensions — run `doctor %s --fix` to re-embed", len(staleIDs), project))
		}
	}

	status := "healthy"
	if len(issues) > 0 {
		status = "warnings"
	}

	return DoctorResult{
		Status:           status,
		Issues:           issues,
		Stats:            stats,
		Embedder:         c.embedder.ModelID(),
		HasRecentSession: len(recent) > 0,
	}, nil
}

// DoctorFixResult — Go extension: outcome of doctor --fix.
type DoctorFixResult struct {
	ReEmbedded int      `json:"re_embedded"`
	Failed     int      `json:"failed"`
	Errors     []string `json:"errors"`
}

// MemDoctorFix — Go extension (CLI `doctor <project> --fix`): re-embed every
// observation whose stored vectors use legacy dimensions. Insert replaces
// old-dims rows (SQLiteVec), then the embedder version is re-stamped so the
// drift detector goes quiet. No-op when the store has no stale dims.
func (c *GinapseCore) MemDoctorFix(project string) (DoctorFixResult, error) {
	res := DoctorFixResult{Errors: []string{}}
	probe, ok := c.vectors.(StaleDimsProbe)
	if !ok {
		return res, nil // nothing to probe (fixture stub / file store)
	}
	staleIDs, err := probe.StaleDimsIDs(c.embedder.Dims())
	if err != nil {
		return res, err
	}
	if len(staleIDs) == 0 {
		return res, nil
	}

	for _, id := range staleIDs {
		obs, found, err := c.store.GetByID(id)
		if err != nil {
			return res, err
		}
		if !found {
			continue // vector row without a live observation — Insert refresh below can't run
		}
		emb, err := c.embedder.Embed(&obs)
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", id, err))
			continue
		}
		if err := c.vectors.Insert(obs.ID, emb); err != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", id, err))
			continue
		}
		res.ReEmbedded++
	}

	// Re-stamp the embedder version so re_embed / doctor stop flagging drift.
	if meta, ok := c.vectors.(VectorMeta); ok {
		if res.Failed == 0 {
			_ = meta.SetEmbedderVersion(c.embedder.ModelID())
		}
	}
	return res, nil
}

// ────────────────────────────────────────────
// v0.5 — MemoryNavigator + GraphEnrichmentPipeline (core-method parity
// with TS; surfaced in Go via CLI subcommands `navigate` / `enrich`).
// ────────────────────────────────────────────

// MemNavigate — TS mem_navigate(project, question, opts).
func (c *GinapseCore) MemNavigate(project, question string, opts NavigateOpts) (*NavigatorResult, error) {
	return c.navigator.Ask(project, question, opts)
}

// MemEnrich — TS mem_enrich(project, type, ratePerSec).
func (c *GinapseCore) MemEnrich(project string, jobType EnrichmentJobType, ratePerSec float64) (EnrichmentJob, error) {
	return c.enrichment.RunJob(project, jobType, ratePerSec)
}

// ────────────────────────────────────────────
// Fase 7 — IDecisionEngine (Go-only extension; TS has no equivalent).
// ────────────────────────────────────────────

// SetDecisionEngine — swap the decision engine (CLI: GINAPSE_DECISIONS=jev).
func (c *GinapseCore) SetDecisionEngine(e decision.Engine) { c.decisionEngine = e }

// DecisionEngine — the active engine.
func (c *GinapseCore) DecisionEngine() decision.Engine { return c.decisionEngine }

// MemDecide — run a typed decision over store-backed candidates. Candidates
// are hydrated from the store so their privacy tier is enforced by the
// engine (guardrail 1: session/redacted never leave the binary via Jev).
func (c *GinapseCore) MemDecide(project string, task decision.Task, query string, candidateIDs []string) (decision.Decision, error) {
	in := decision.Input{
		Task:    task,
		Query:   query,
		Context: map[string]string{"project": project},
	}
	for _, id := range candidateIDs {
		obs, ok, err := c.store.GetByID(id)
		if err != nil {
			return decision.Decision{}, err
		}
		if !ok {
			return decision.Decision{}, fmt.Errorf("candidate %q not found", id)
		}
		in.Candidates = append(in.Candidates, decision.Candidate{
			ID: obs.ID, Text: obs.Title + " " + obs.Content, Privacy: obs.Privacy,
		})
	}
	return c.decisionEngine.Decide(in)
}

// ────────────────────────────────────────────
// 19. mem_merge_projects (admin)
// ────────────────────────────────────────────

func (c *GinapseCore) MemMergeProjects(variants []string, canonical string) (MergeResult, error) {
	merged := int64(0)
	for _, variant := range variants {
		if variant == canonical {
			continue
		}
		obs, err := c.store.GetAll(variant, 1000) // getAll default limit 1000
		if err != nil {
			return MergeResult{}, err
		}
		for _, o := range obs {
			if err := c.store.Update(o.ID, map[string]any{"project": canonical, "updated_at": timeNowMs()}); err != nil {
				return MergeResult{}, err
			}
			merged++
		}
	}
	return MergeResult{Merged: merged, Canonical: canonical}, nil
}

// ────────────────────────────────────────────
// mem_beliefs / mem_belief_get / mem_consolidate
// ────────────────────────────────────────────

func (c *GinapseCore) MemBeliefs(project string, minConfidence float64) ([]Belief, error) {
	return c.store.ListBeliefs(project, minConfidence)
}

type BeliefGetResult struct {
	Belief   Belief        `json:"belief"`
	Evidence []Observation `json:"evidence"`
}

func (c *GinapseCore) MemBeliefGet(id string) (*BeliefGetResult, error) {
	belief, ok, err := c.store.GetBelief(id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	evidence := []Observation{}
	for _, obsID := range belief.EvidenceIDs {
		obs, ok, err := c.store.GetByID(obsID)
		if err != nil {
			return nil, err
		}
		if ok {
			evidence = append(evidence, obs)
		}
	}
	return &BeliefGetResult{Belief: belief, Evidence: evidence}, nil
}

func (c *GinapseCore) MemConsolidate(project string, since *int64) (ConsolidationResult, error) {
	sinceMs := int64(float64(timeNowMs()) - 30*24*60*60*1000)
	if since != nil {
		sinceMs = *since
	}
	return c.consolidator.Consolidate(project, sinceMs)
}

// episodeMinObs — nº mínimo de observaciones en un room para consolidar un
// episodio. Igual que minGroupSize de la consolidación de beliefs.
const episodeMinObs = 3

// episodeMaxChars — tope del contenido del episodio (títulos + extractos).
const episodeMaxChars = 4000

// MemConsolidateEpisodes — consolida cada room del proyecto en un episodio
// buscable: una observación tipo "episode" con topic_key room+"/episode"
// (upsert idempotente) cuyo contenido agrega títulos y extractos de los
// turnos del room. Al guardarse vía MemSave entra al índice vectorial y
// HybridV4 lo recupera como cualquier otra observación. Responde las
// queries de agréación multi-turno que un turno aislado no alcanza.
func (c *GinapseCore) MemConsolidateEpisodes(project string) (int, error) {
	// GetAll con 0 significa "sin límite" en ClickHouse pero LIMIT 0 en
	// SQLite (0 filas); pasar un límite explícito alto funciona en ambos.
	obs, err := c.store.GetAll(project, 100000)
	if err != nil {
		return 0, err
	}
	byRoom := map[string][]Observation{}
	for i := range obs {
		if obs[i].Room == nil || *obs[i].Room == "" || obs[i].Type == ObsEpisode {
			continue
		}
		byRoom[*obs[i].Room] = append(byRoom[*obs[i].Room], obs[i])
	}
	created := 0
	for room, list := range byRoom {
		if len(list) < episodeMinObs {
			continue
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedAt < list[j].CreatedAt })
		var b strings.Builder
		b.WriteString("Episode summary of " + room + "\n")
		for i := range list {
			if b.Len() > episodeMaxChars {
				break
			}
			b.WriteString("- " + list[i].Title + ": " + BuildExcerpt(list[i].Content, 160) + "\n")
		}
		tk := room + "/episode"
		content := b.String()
		if existing, ok, err := c.store.FindByTopicKey(tk, project, "project"); err == nil && ok && existing.Content == content {
			continue // sin cambios: no re-embeddar
		}
		res, err := c.MemSave(MemSaveInput{
			Title:    "Episode: " + room,
			Type:     ObsEpisode,
			Content:  content,
			TopicKey: &tk,
			Scope:    "project",
			Project:  project,
			Privacy:  "local",
		})
		if err != nil {
			return created, err
		}
		// C2-lite: el contenido del episodio (4000 chars ≈ 900 tokens) se
		// trunca a 512 tokens en drawer/root, dejando sin vector los turnos
		// finales. Re-embedamos la segunda mitad de los turnos en
		// vectors_room, que HybridV4 ya fusiona por RRF sin tocar el texto
		// de BM25 ni el esquema de vectores.
		if tail := episodeTailText(room, content); tail != "" {
			vec, err := c.embedder.EmbedQuery(tail, map[string]any{"level": "room"})
			if err != nil {
				return created, fmt.Errorf("episode tail embed %s: %w", res.ID, err)
			}
			if err := c.vectors.Insert(res.ID, EmbeddingMap{Room: vec}); err != nil {
				return created, fmt.Errorf("episode tail vector %s: %w", res.ID, err)
			}
		}
		created++
	}
	return created, nil
}

// episodeTailText devuelve la segunda mitad de los turnos de un episodio
// (sin la cabecera), precedida del room, para darle un vector propio en
// vectors_room cuando drawer/root truncan el contenido por límite de tokens.
func episodeTailText(room, content string) string {
	lines := strings.Split(strings.TrimSpace(content), "\n")
	if len(lines) < 5 { // cabecera + <4 turnos: ya cabe entero en 512 tokens
		return ""
	}
	turns := lines[1:]
	tail := strings.Join(turns[len(turns)/2:], "\n")
	if strings.TrimSpace(tail) == "" {
		return ""
	}
	return room + ":\n" + tail
}

// ────────────────────────────────────────────
// Internal: detect relations after a new save
// ────────────────────────────────────────────

func (c *GinapseCore) detectRelations(obs Observation, contentEmbedding []float64) error {
	similar, err := c.vectors.Query(contentEmbedding, "drawer", 10, 0.80, true)
	if err != nil {
		return err
	}

	for _, match := range similar {
		if match.ID == obs.ID {
			continue
		}
		candidate, ok, err := c.store.GetByID(match.ID)
		if err != nil {
			return err
		}
		if !ok || candidate.DeletedAt != nil {
			continue
		}

		typ, provenance, confidence := inferRelationType(obs, candidate, match.Score)
		if typ == "" {
			continue
		}

		// .catch(() => {}) — ignore duplicate key errors
		_ = c.store.SaveRelation(Relation{
			SourceID:   obs.ID,
			TargetID:   match.ID,
			Type:       typ,
			Strength:   match.Score,
			Evidence:   "auto: semantic similarity " + toFixed3(match.Score),
			CreatedAt:  timeNowMs(),
			Provenance: provenance,
			ProvSet:    true,
			Confidence: confidence,
			ConfSet:    true,
			Extractor:  strPtrOrNil("auto-similarity"),
		})
	}
	return nil
}

// ────────────────────────────────────────────
// Private helpers
// ────────────────────────────────────────────

func inferRelationType(obs, candidate Observation, score float64) (string, string, float64) {
	// Same topic_key → supersedes
	if obs.TopicKey != nil && candidate.TopicKey != nil && *obs.TopicKey == *candidate.TopicKey {
		return "supersedes", "EXTRACTED", 0.95
	}
	// Same room + high similarity → extends
	if obs.Room != nil && candidate.Room != nil && *obs.Room == *candidate.Room && score > 0.90 {
		return "extends", "EXTRACTED", math.Min(0.95, score)
	}
	// High similarity, ambiguous type → related, EXTRACTED
	if score > 0.90 {
		return "related", "EXTRACTED", math.Min(0.95, score)
	}
	// Medium similarity → related, INFERRED
	if score > 0.85 {
		return "related", "INFERRED", math.Min(0.85, score)
	}
	// Below threshold: do not persist
	return "", "INFERRED", score
}

func formatSessionSummary(input MemSessionSummaryInput) string {
	return strings.Join([]string{
		"Goal: " + orDash(input.Goal),
		"Discoveries: " + orDash(input.Discoveries),
		"Accomplished: " + orDash(input.Accomplished),
		"Next steps: " + orDash(input.NextSteps),
		"Files: " + orDash(input.Files),
	}, "\n")
}

func orDash(s *string) string {
	if s == nil {
		return "—"
	}
	return *s
}

// toFixed3 — JS n.toFixed(3)
func toFixed3(n float64) string {
	return strconv.FormatFloat(n, 'f', 3, 64)
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func strPtr(s string) *string { return &s }

func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// toCompatErr preserves the exact JS `String(err)` message for errorResult.
func toCompatErr(msg string) error {
	return &TSCompatError{Msg: msg}
}
