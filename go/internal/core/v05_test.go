// Tests for the v0.5 cognitive-architecture ports: topology, navigator,
// enrichment, and the doctor legacy-dims fix.
package core_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
	"ginapse-go/internal/vector"
)

// newProdStore — prod-wired store (v0.5 columns present).
func newProdStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"), store.SchemaSQL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatalf("EnsureProdSchema: %v", err)
	}
	return st
}

// saveObs — minimal observation insert. Scope is unique per observation so
// topic_key UNIQUE(topic_key, project, scope) never blocks shared keys.
func saveObs(t *testing.T, st *store.Store, id, project, room, content string, createdAt int64, scope ...string) {
	t.Helper()
	r := room
	sc := "project"
	if len(scope) > 0 {
		sc = scope[0]
	}
	obs := core.Observation{
		ID: id, Title: "t-" + id, Type: core.ObsDiscovery, Content: content,
		Scope: sc, Project: project, Room: &r, SessionID: "s",
		Privacy: "public", ContentHash: id, Strength: 1.0,
		LastAccessed: createdAt, CreatedAt: createdAt, UpdatedAt: createdAt,
	}
	if _, err := st.Save(obs); err != nil {
		t.Fatalf("save %s: %v", id, err)
	}
}

// ── Topology ─────────────────────────────────

func TestTopologyFrequencyFallback(t *testing.T) {
	st := newProdStore(t)
	// 8 obs in roomA, 2 in roomB, one shared topic key → 1 cross-room edge
	// (< 20) → frequency fallback; centrality must equal frequency.
	tk := "arch/storage"
	for i := 0; i < 8; i++ {
		saveObs(t, st, fmt.Sprintf("a%d", i), "p", "roomA", "content", int64(1000+i))
	}
	for i := 0; i < 2; i++ {
		// b0 shares a0's topic key → must differ in scope (UNIQUE constraint).
		saveObs(t, st, fmt.Sprintf("b%d", i), "p", "roomB", "content", int64(2000+i), "personal")
	}
	if err := st.Update("a0", map[string]any{"topic_key": tk}); err != nil {
		t.Fatal(err)
	}
	if err := st.Update("b0", map[string]any{"topic_key": tk}); err != nil {
		t.Fatal(err)
	}

	topo := core.NewProjectTopology(st)
	res, err := topo.Compute("p", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.UsesFrequencyFallback {
		t.Fatalf("expected frequency fallback with %d cross-room edges", res.CrossRoomRelationCount)
	}
	if res.CrossRoomRelationCount != 1 {
		t.Fatalf("cross-room = %d, want 1", res.CrossRoomRelationCount)
	}
	if len(res.Topics) != 2 {
		t.Fatalf("topics = %d, want 2", len(res.Topics))
	}
	// roomA: freq 0.8, roomB: 0.2 — sorted desc.
	if res.Topics[0].Room != "roomA" || res.Topics[0].Frequency != 0.8 {
		t.Fatalf("top topic %+v", res.Topics[0])
	}
	if res.Topics[0].Centrality != 0.8 {
		t.Fatalf("fallback centrality = %v, want 0.8", res.Topics[0].Centrality)
	}
}

func TestTopologyPageRankMode(t *testing.T) {
	st := newProdStore(t)
	// 20 distinct observations per room, each pair sharing one topic key
	// (topic_key is UNIQUE per (project, scope), so roomB uses "personal").
	for i := 0; i < 20; i++ {
		saveObs(t, st, fmt.Sprintf("a%02d", i), "p", "roomA", "content", int64(1000+i))
		saveObs(t, st, fmt.Sprintf("b%02d", i), "p", "roomB", "content", int64(2000+i), "personal")
		if err := st.Update(fmt.Sprintf("a%02d", i), map[string]any{"topic_key": fmt.Sprintf("topic/%02d", i)}); err != nil {
			t.Fatal(err)
		}
		if err := st.Update(fmt.Sprintf("b%02d", i), map[string]any{"topic_key": fmt.Sprintf("topic/%02d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	topo := core.NewProjectTopology(st)
	res, err := topo.Compute("p", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.UsesFrequencyFallback {
		t.Fatal("expected PageRank mode at 20 cross-room edges")
	}
	if res.CrossRoomRelationCount != 20 {
		t.Fatalf("cross-room = %d, want 20", res.CrossRoomRelationCount)
	}
}

func TestTopologyHubsOrphansGaps(t *testing.T) {
	st := newProdStore(t)
	saveObs(t, st, "hub", "p", "roomA", "hub content", 1000)
	saveObs(t, st, "orphan", "p", "roomA", "orphan content", int64(1001))
	saveObs(t, st, "sparse", "p", "sparse-room", "sparse content", int64(1002))
	if err := st.Update("hub", map[string]any{"relation_degree": int64(5)}); err != nil {
		t.Fatal(err)
	}

	topo := core.NewProjectTopology(st)
	res, err := topo.Compute("p", false)
	if err != nil {
		t.Fatal(err)
	}
	// Hub: highest relation_degree first.
	if len(res.KnowledgeHubs) != 1 || res.KnowledgeHubs[0].ObservationID != "hub" || res.KnowledgeHubs[0].RelationDegree != 5 {
		t.Fatalf("hubs = %+v", res.KnowledgeHubs)
	}
	// Orphan: relation_degree == 0 (hub and sparse too — both have degree 0).
	ids := map[string]bool{}
	for _, o := range res.Orphaned {
		ids[o.ID] = true
	}
	if !ids["orphan"] || !ids["sparse"] || ids["hub"] {
		t.Fatalf("orphaned = %+v", res.Orphaned)
	}
	// Gap: sparse-room has 1 obs < 3.
	found := false
	for _, g := range res.KnowledgeGaps {
		if g.Room == "sparse-room" && g.Reason == "sparse_room" && g.ObservationCount == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("gaps = %+v", res.KnowledgeGaps)
	}
}

func TestTopologySuggestedTopicLabelQuirk(t *testing.T) {
	st := newProdStore(t)
	// roomA: 15 of 63 obs (freq 0.238 > 0.1), isolated in the room graph →
	// PageRank = 1/25 rooms = 0.04 < 0.05. TS quirk preserved: fires on high
	// frequency + LOW centrality but labels the reason
	// "low_freq_high_centrality".
	for i := 0; i < 15; i++ {
		saveObs(t, st, fmt.Sprintf("a%02d", i), "p", "roomA", "content", int64(1000+i))
	}
	// roomB: hub with one topic key per observation (scope "project");
	// 22 leaf rooms + roomC repeat those keys under scope "personal"
	// (UNIQUE(topic_key, project, scope)) → 23 cross-room edges ≥ 20
	// → PageRank mode, and roomB pulls mass from the leaves while roomA
	// stays isolated at 1/25.
	for j := 0; j < 24; j++ {
		saveObs(t, st, fmt.Sprintf("b%02d", j), "p", "roomB", "content", int64(2000+j))
		if err := st.Update(fmt.Sprintf("b%02d", j), map[string]any{"topic_key": fmt.Sprintf("topic/%02d", j)}); err != nil {
			t.Fatal(err)
		}
	}
	for j := 0; j < 22; j++ {
		id := fmt.Sprintf("r%02d", j)
		saveObs(t, st, id, "p", fmt.Sprintf("leaf%02d", j), "content", int64(3000+j), "personal")
		if err := st.Update(id, map[string]any{"topic_key": fmt.Sprintf("topic/%02d", j)}); err != nil {
			t.Fatal(err)
		}
	}
	saveObs(t, st, "c0", "p", "roomC", "content", 4000, "personal")
	if err := st.Update("c0", map[string]any{"topic_key": "topic/22"}); err != nil {
		t.Fatal(err)
	}
	topo := core.NewProjectTopology(st)
	res, err := topo.Compute("p", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.UsesFrequencyFallback {
		t.Fatal("expected PageRank mode")
	}
	var roomA *core.TopicNode
	for i := range res.Topics {
		if res.Topics[i].Room == "roomA" {
			roomA = &res.Topics[i]
		}
	}
	if roomA == nil || roomA.Frequency <= 0.1 || roomA.Centrality >= 0.05 {
		t.Fatalf("roomA node = %+v (want freq > 0.1, centrality < 0.05)", roomA)
	}
	var hit *core.SuggestedTopic
	for i := range res.SuggestedTopics {
		if res.SuggestedTopics[i].TopicKey == "roomA" {
			hit = &res.SuggestedTopics[i]
		}
	}
	if hit == nil {
		t.Fatalf("roomA not suggested; suggested=%+v", res.SuggestedTopics)
	}
	if hit.Reason != "low_freq_high_centrality" {
		t.Fatalf("reason = %q (TS label quirk must be preserved)", hit.Reason)
	}
}

func TestUpdateProjectCentrality(t *testing.T) {
	st := newProdStore(t)
	saveObs(t, st, "o1", "p", "roomA", "content", 1000)

	topo := core.NewProjectTopology(st)
	obs, err := st.GetAll("p", 100)
	if err != nil {
		t.Fatal(err)
	}
	// saliency 0.5 → 0.7*0.5 + 0.3*0.8 = 0.59; centrality 0 → 0.8.
	if err := topo.UpdateProjectCentrality(obs, map[string]float64{"roomA": 0.8}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.GetByID("o1")
	if err != nil || !ok {
		t.Fatalf("get: %v %v", ok, err)
	}
	if got.ProjectCentrality != 0.8 {
		t.Fatalf("centrality = %v, want 0.8", got.ProjectCentrality)
	}
	if got.Saliency < 0.5899 || got.Saliency > 0.5901 {
		t.Fatalf("saliency = %v, want 0.59", got.Saliency)
	}
	// Re-run with the same centrality: diff ≤ 0.01 → no write.
	obs2, _ := st.GetAll("p", 100)
	if err := topo.UpdateProjectCentrality(obs2, map[string]float64{"roomA": 0.8}); err != nil {
		t.Fatal(err)
	}
	got2, _, _ := st.GetByID("o1")
	if got2.UpdatedAt != got.UpdatedAt {
		t.Fatal("expected no update when centrality diff ≤ 0.01")
	}
}

// ── Navigator ────────────────────────────────

func TestNavigatorRouting(t *testing.T) {
	st := newProdStore(t)
	nav := core.NewMemoryNavigator(st, core.NewProjectTopology(st))
	cases := []struct{ q, want string }{
		{"what are the main topics?", "main topics"},
		{"main topics", "main topics"},
		{"central topics", "main topics"},
		{"what's missing", "missing"},
		{"knowledge gaps", "missing"},
		{"how has this evolved", "evolved"},
		{"growth", "evolved"},
		{"why did we choose sqlite", "why"},
		{"rationale", "why"},
		{"what are we unsure about", "unsure"},
		{"low confidence", "unsure"},
		{"contradictions", "unsure"},
		{"hello there", "general"},
	}
	for _, tc := range cases {
		res, err := nav.Ask("p", tc.q, core.NavigateOpts{})
		if err != nil {
			t.Fatalf("ask(%q): %v", tc.q, err)
		}
		if res.MatchedIntent != tc.want {
			t.Errorf("route(%q) = %q, want %q", tc.q, res.MatchedIntent, tc.want)
		}
	}
}

func TestNavigatorWhyChain(t *testing.T) {
	st := newProdStore(t)
	saveObs(t, st, "reason-obs", "p", "roomA", "because storage was the bottleneck", 1000)
	saveObs(t, st, "target-obs", "p", "roomA", "we use WAL mode", int64(1001))
	rel := core.Relation{
		SourceID: "reason-obs", TargetID: "target-obs", Type: "rationale_for",
		Strength: 0.7, Evidence: "explicit", CreatedAt: 1002,
		Provenance: core.ProvInferred, ProvSet: true,
		Confidence: 0.7, ConfSet: true,
	}
	if err := st.SaveRelation(rel); err != nil {
		t.Fatal(err)
	}

	nav := core.NewMemoryNavigator(st, core.NewProjectTopology(st))
	res, err := nav.Ask("p", "why", core.NavigateOpts{Target: "target-obs"})
	if err != nil {
		t.Fatal(err)
	}
	if res.MatchedIntent != "why" {
		t.Fatalf("intent = %q", res.MatchedIntent)
	}
	// TS quirk preserved: getRelations is bidirectional, so the BFS visits
	// the edge from both ends → the chain carries 2 entries (reason at
	// depth 1, the target itself re-traced at depth 2).
	if !strings.Contains(res.Answer, "Traced 2 rationale edge") {
		t.Fatalf("answer = %q", res.Answer)
	}
	data, ok := res.Data.(core.WhyData)
	if !ok || len(data.Chain) != 2 {
		t.Fatalf("data = %+v", res.Data)
	}
	if data.Chain[0].Observation.ID != "reason-obs" || data.Chain[0].Depth != 1 {
		t.Fatalf("chain[0] = %+v", data.Chain[0])
	}
	if data.Chain[0].RelationProvenance != "INFERRED" || data.Chain[0].RelationConfidence != 0.7 {
		t.Fatalf("chain[0] rel = %+v", data.Chain[0])
	}
}

func TestNavigatorWhyNoTarget(t *testing.T) {
	st := newProdStore(t)
	nav := core.NewMemoryNavigator(st, core.NewProjectTopology(st))
	res, err := nav.Ask("p", "why", core.NavigateOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Answer, "Rationale coverage") {
		t.Fatalf("answer = %q", res.Answer)
	}
}

func TestNavigatorGeneralFallback(t *testing.T) {
	st := newProdStore(t)
	saveObs(t, st, "o1", "p", "roomA", "content", 1000)
	nav := core.NewMemoryNavigator(st, core.NewProjectTopology(st))
	res, err := nav.Ask("p", "tell me things", core.NavigateOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if res.MatchedIntent != "general" {
		t.Fatalf("intent = %q", res.MatchedIntent)
	}
	if !strings.Contains(res.Answer, `has 1 observations across 1 rooms`) {
		t.Fatalf("answer = %q", res.Answer)
	}
}

// ── Enrichment ───────────────────────────────

// fixedEmbedder — drawer vectors controlled per observation id, for
// deterministic rescore outcomes. Dims configurable for the doctor test.
type fixedEmbedder struct {
	dims    int64
	vectors map[string][]float64 // by obs id (drawer level)
}

func (f *fixedEmbedder) Embed(obs *core.Observation) (core.EmbeddingMap, error) {
	v := f.vectors[obs.ID]
	if v == nil {
		v = make([]float64, f.dims)
	}
	return core.EmbeddingMap{Root: v, Wing: v, Room: v, Drawer: v}, nil
}
func (f *fixedEmbedder) EmbedQuery(text string, _ map[string]any) ([]float64, error) {
	return make([]float64, f.dims), nil
}
func (f *fixedEmbedder) ModelID() string { return "fixed-embedder" }
func (f *fixedEmbedder) Dims() int64     { return f.dims }

func TestRescorePromoteDemote(t *testing.T) {
	st := newProdStore(t)
	saveObs(t, st, "s1", "p", "roomA", "src one", 1000)
	saveObs(t, st, "t1", "p", "roomA", "tgt one", int64(1001))
	saveObs(t, st, "s2", "p", "roomA", "src two", int64(1002))
	saveObs(t, st, "t2", "p", "roomA", "tgt two", int64(1003))

	// pair1: identical vectors (cosine 1.0), old 0.5 → promote to EXTRACTED.
	// pair2: orthogonal vectors (cosine 0), old 0.8 → demote to AMBIGUOUS.
	emb := &fixedEmbedder{dims: 4, vectors: map[string][]float64{
		"s1": {1, 0, 0, 0}, "t1": {1, 0, 0, 0},
		"s2": {1, 0, 0, 0}, "t2": {0, 1, 0, 0},
	}}
	saveRel := func(src, tgt string, conf float64) {
		t.Helper()
		if err := st.SaveRelation(core.Relation{
			SourceID: src, TargetID: tgt, Type: "related", Strength: conf,
			Evidence: "test", CreatedAt: 1000,
			Provenance: core.ProvInferred, ProvSet: true,
			Confidence: conf, ConfSet: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	saveRel("s1", "t1", 0.5)
	saveRel("s2", "t2", 0.8)

	pipe := core.NewGraphEnrichmentPipeline(st, stub.NewStubVectorStore(), emb, core.NewProjectTopology(st))
	res, err := pipe.RescoreInferredRelations("p", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Promoted != 1 || res.Demoted != 1 || res.Unchanged != 0 {
		t.Fatalf("rescore = %+v, want promote=1 demote=1", res)
	}
	rels1, _ := st.GetRelations("s1")
	if rels1[0].Provenance != core.ProvExtracted || rels1[0].Confidence < 0.99 {
		t.Fatalf("pair1 = %+v", rels1[0])
	}
	rels2, _ := st.GetRelations("s2")
	if rels2[0].Provenance != core.ProvAmbiguous || rels2[0].Confidence > 0.001 {
		t.Fatalf("pair2 = %+v", rels2[0])
	}
}

func TestExtractHistoricalRationale(t *testing.T) {
	st := newProdStore(t)
	saveObs(t, st, "o1", "p", "roomA", "Chose FTS5 because built-in sqlite ships it", 1000)
	// Too-short reason (< 10 chars) → skipped.
	saveObs(t, st, "o2", "p", "roomA", "fast since v2", int64(1001))
	// No pattern → skipped.
	saveObs(t, st, "o3", "p", "roomA", "nothing to see here", int64(1002))

	pipe := core.NewGraphEnrichmentPipeline(st, stub.NewStubVectorStore(),
		stub.DeterministicEmbedder{}, core.NewProjectTopology(st))
	res, err := pipe.ExtractHistoricalRationale("p", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res["extracted"] != 1 {
		t.Fatalf("extracted = %v, want 1", res)
	}
	// Rationale observation + edge created for o1.
	rels, _ := st.GetRelations("o1")
	var rrel *core.Relation
	for i := range rels {
		if rels[i].Type == "rationale_for" {
			rrel = &rels[i]
		}
	}
	if rrel == nil {
		t.Fatal("no rationale_for edge for o1")
	}
	if rrel.SourceID == "o1" || rrel.TargetID != "o1" {
		t.Fatalf("edge direction wrong: %+v", rrel)
	}
	if rrel.Confidence != 0.7 || rrel.Provenance != core.ProvInferred {
		t.Fatalf("edge = %+v", rrel)
	}
	if rrel.Extractor == nil || *rrel.Extractor != "pattern-regex-retro" {
		t.Fatalf("extractor = %v", rrel.Extractor)
	}
	rationaleObs, ok, _ := st.GetByID(rrel.SourceID)
	if !ok || rationaleObs.Type != core.ObsRationale {
		t.Fatalf("rationale obs = %+v ok=%v", rationaleObs, ok)
	}
	if rationaleObs.Saliency != 0.55 {
		t.Fatalf("saliency = %v, want 0.55 (prod column)", rationaleObs.Saliency)
	}
	if rationaleObs.EvidenceCount != 1 {
		t.Fatalf("evidence_count = %v, want 1", rationaleObs.EvidenceCount)
	}
	// Second run: o1 already has a rationale_for edge → no duplicates.
	res2, err := pipe.ExtractHistoricalRationale("p", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res2["extracted"] != 0 {
		t.Fatalf("second run extracted = %v, want 0", res2)
	}
}

func TestReEmbedNoDriftNoOp(t *testing.T) {
	st := newProdStore(t)
	saveObs(t, st, "o1", "p", "roomA", "content", 1000)
	// StubVectorStore implements no VectorMeta → no stored version → no drift.
	pipe := core.NewGraphEnrichmentPipeline(st, stub.NewStubVectorStore(),
		stub.DeterministicEmbedder{}, core.NewProjectTopology(st))
	res, err := pipe.ReEmbedObservations("p", 5, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ReEmbedded != 0 {
		t.Fatalf("reEmbedded = %d, want 0 (no drift)", res.ReEmbedded)
	}
}

func TestEnrichRunJobRefreshTopology(t *testing.T) {
	st := newProdStore(t)
	saveObs(t, st, "o1", "p", "roomA", "content", 1000)
	pipe := core.NewGraphEnrichmentPipeline(st, stub.NewStubVectorStore(),
		stub.DeterministicEmbedder{}, core.NewProjectTopology(st))
	job, err := pipe.RunJob("p", core.JobRefreshTopology, 0)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "completed" || job.Project != "p" || job.Type != "refresh_topology" {
		t.Fatalf("job = %+v", job)
	}
	if job.CompletedAt == nil || *job.CompletedAt < job.StartedAt {
		t.Fatalf("timestamps = %+v", job)
	}
}

// ── Doctor legacy-dims fix (real SQLiteVec) ──

func TestDoctorFixLegacyDims(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	st, err := store.Open(dbPath, store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatal(err)
	}
	sv, err := vector.OpenSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sv.Close() })

	// Current embedder: 384 dims. Pre-existing vectors: 256 (legacy).
	emb := &fixedEmbedder{dims: 384}
	legacy := make([]float64, 256)
	for i := range legacy {
		legacy[i] = 0.1
	}
	saveObs(t, st, "o1", "p", "roomA", "content one", 1000)
	saveObs(t, st, "o2", "p", "roomA", "content two", int64(1001))
	for _, id := range []string{"o1", "o2"} {
		if err := sv.Insert(id, core.EmbeddingMap{Root: legacy, Wing: legacy, Room: legacy, Drawer: legacy}); err != nil {
			t.Fatal(err)
		}
	}

	c := core.NewGinapseCore(st, sv, emb, stub.StableScheduler{})

	// Doctor flags the legacy dims.
	doc, err := c.MemDoctor("p")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, issue := range doc.Issues {
		if strings.Contains(issue, "legacy dimensions") && strings.Contains(issue, "2 vector(s)") {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v", doc.Issues)
	}

	// Fix re-embeds all stale vectors and re-stamps the version.
	fix, err := c.MemDoctorFix("p")
	if err != nil {
		t.Fatal(err)
	}
	if fix.ReEmbedded != 2 || fix.Failed != 0 {
		t.Fatalf("fix = %+v", fix)
	}
	stale, err := sv.StaleDimsIDs(emb.Dims())
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 0 {
		t.Fatalf("stale after fix = %v", stale)
	}
	if v, _ := sv.EmbedderVersion(); v != "fixed-embedder" {
		t.Fatalf("embedder version stamp = %q", v)
	}

	// Doctor is quiet now.
	doc2, err := c.MemDoctor("p")
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range doc2.Issues {
		if strings.Contains(issue, "legacy dimensions") {
			t.Fatalf("issue still present after fix: %q", issue)
		}
	}
}

// ── Fase 7: MemDecide (decision engine, heuristic default) ──

func TestMemDecideHeuristic(t *testing.T) {
	st := newProdStore(t)
	saveObs(t, st, "c1", "p", "roomA", "sqlite WAL checkpoint tuning", 1000)
	saveObs(t, st, "c2", "p", "roomA", "cooking recipes for dinner", 1001)

	c := core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{})
	if c.DecisionEngine().Name() != "heuristic" {
		t.Fatalf("default engine = %q", c.DecisionEngine().Name())
	}
	d, err := c.MemDecide("p", "rank_candidates", "sqlite WAL checkpoint", []string{"c1", "c2"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Label != "c1" || d.Engine != "heuristic" {
		t.Fatalf("decision = %+v", d)
	}
	// Unknown candidate → error.
	if _, err := c.MemDecide("p", "rank_candidates", "q", []string{"nope"}); err == nil {
		t.Fatal("expected error for missing candidate")
	}
}
