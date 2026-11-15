import { describe, expect, it, beforeEach } from "vitest";
import { randomUUID } from "node:crypto";
import { ProjectTopology } from "../src/core/topology";
import { GraphEnrichmentPipeline } from "../src/core/enrichment";
import { GraphRetriever } from "../src/core/graph-retrieval";
import type { Observation, ObsType } from "../src/core/types";
import {
  buildTestCore,
  type InMemoryStore,
  type InMemoryVectorStore,
} from "./helpers";

function makeRawObs(overrides: {
  id?: string;
  title?: string;
  type?: ObsType;
  content?: string;
  topic_key?: string | null;
  room?: string | null;
  project?: string;
  session_id?: string;
  saliency?: number;
  relation_degree?: number;
  contradiction_count?: number;
  project_centrality?: number;
  created_at?: number;
  updated_at?: number;
} = {}): Observation {
  const now = Date.now();
  const topicKey = overrides.topic_key ?? "architecture/test";
  const room = overrides.room ?? (topicKey ? topicKey.split("/")[0] ?? null : null);
  return {
    id: overrides.id ?? randomUUID(),
    title: overrides.title ?? "Test observation",
    type: overrides.type ?? "architecture",
    content: overrides.content ?? "default content for v0.5 cognitive tests",
    verbatim: null,
    topic_key: topicKey,
    scope: "project",
    project: overrides.project ?? "v05-project",
    room,
    session_id: overrides.session_id ?? "sess-1",
    agent: null,
    prompt_context: null,
    privacy: "public",
    content_hash: randomUUID(),
    strength: 1.0,
    access_count: 0,
    last_accessed: now,
    archived_at: null,
    saliency: overrides.saliency ?? 0.5,
    pinned: false,
    relation_degree: overrides.relation_degree ?? 0,
    contradiction_count: overrides.contradiction_count ?? 0,
    project_centrality: overrides.project_centrality ?? 0,
    evidence_count: 1,
    merged_from: null,
    duplicate_count: 0,
    revision_count: 0,
    last_seen_at: null,
    deleted_at: null,
    created_at: overrides.created_at ?? now,
    updated_at: overrides.updated_at ?? overrides.created_at ?? now,
    superseded_by: null,
  };
}

async function saveMany(store: InMemoryStore, observations: Observation[]): Promise<void> {
  for (const obs of observations) {
    await store.save(obs);
  }
}

interface TopologyHandle {
  store: InMemoryStore;
  vectors: InMemoryVectorStore;
  topology: ProjectTopology;
}

function setupTopology(): TopologyHandle {
  const { store, vectors } = buildTestCore();
  return { store, vectors, topology: new ProjectTopology(store, vectors) };
}

describe("ProjectTopology — v0.5 structural analysis", () => {
  let h: TopologyHandle;

  beforeEach(() => {
    h = setupTopology();
  });

  it("9.2 computes room frequency as obs_in_room / total_project_obs", async () => {
    await saveMany(h.store, [
      makeRawObs({ room: "auth", topic_key: "auth/a" }),
      makeRawObs({ room: "auth", topic_key: "auth/b" }),
      makeRawObs({ room: "auth", topic_key: "auth/c" }),
      makeRawObs({ room: "auth", topic_key: "auth/d" }),
      makeRawObs({ room: "billing", topic_key: "billing/a" }),
    ]);

    const result = await h.topology.compute("v05-project");
    const auth = result.topics.find(t => t.room === "auth");
    const billing = result.topics.find(t => t.room === "billing");

    expect(auth?.frequency).toBeCloseTo(0.8, 5);
    expect(billing?.frequency).toBeCloseTo(0.2, 5);
  });

  it("9.3 uses frequency fallback when the cross-room graph is sparse", async () => {
    await saveMany(h.store, [
      makeRawObs({ room: "auth", topic_key: "auth/a" }),
      makeRawObs({ room: "auth", topic_key: "auth/b" }),
      makeRawObs({ room: "billing", topic_key: "billing/a" }),
      makeRawObs({ room: "security", topic_key: "security/a" }),
    ]);

    const result = await h.topology.compute("v05-project");

    expect(result.cross_room_relation_count).toBeLessThan(20);
    expect(result.uses_frequency_fallback).toBe(true);
    for (const topic of result.topics) {
      expect(topic.centrality).toBeCloseTo(topic.frequency, 5);
    }
  });

  it("9.4 ranks central_topics by room PageRank when the room graph is mature", async () => {
    const observations: Observation[] = [];

    // High-frequency peripheral room with no cross-room edges.
    for (let i = 0; i < 30; i++) {
      observations.push(makeRawObs({ room: "logs", topic_key: `logs/${i}`, title: `Log ${i}` }));
    }

    // Star topology: auth shares 20 distinct topic keys with 20 peripheral rooms.
    for (let i = 0; i < 20; i++) {
      observations.push(makeRawObs({ room: "auth", topic_key: `bridge/${i}`, title: `Auth bridge ${i}` }));
      observations.push(makeRawObs({ room: `service-${i}`, topic_key: `bridge/${i}`, title: `Service bridge ${i}` }));
    }
    await saveMany(h.store, observations);

    const result = await h.topology.compute("v05-project");
    const auth = result.topics.find(t => t.room === "auth");
    const logs = result.topics.find(t => t.room === "logs");

    expect(result.cross_room_relation_count).toBe(20);
    expect(result.uses_frequency_fallback).toBe(false);
    expect(result.topics[0]?.room).toBe("auth");
    expect(auth?.centrality).toBeGreaterThan(logs?.centrality ?? 0);
    expect(auth?.frequency).toBeLessThan(logs?.frequency ?? 0);
  });

  it("9.5 reports orphaned observations using relation_degree = 0", async () => {
    const orphan = makeRawObs({ title: "Orphaned", relation_degree: 0 });
    const connected = makeRawObs({ title: "Connected", relation_degree: 2 });
    await saveMany(h.store, [orphan, connected]);

    const result = await h.topology.compute("v05-project");

    expect(result.orphaned.map(o => o.id)).toContain(orphan.id);
    expect(result.orphaned.map(o => o.id)).not.toContain(connected.id);
  });

  it("9.6 identifies knowledge gaps for rooms with fewer than 3 observations", async () => {
    await saveMany(h.store, [
      makeRawObs({ room: "auth", topic_key: "auth/a" }),
      makeRawObs({ room: "auth", topic_key: "auth/b" }),
      makeRawObs({ room: "auth", topic_key: "auth/c" }),
      makeRawObs({ room: "billing", topic_key: "billing/a" }),
      makeRawObs({ room: "security", topic_key: "security/a" }),
      makeRawObs({ room: "security", topic_key: "security/b" }),
    ]);

    const result = await h.topology.compute("v05-project");

    expect(result.knowledge_gaps).toEqual(expect.arrayContaining([
      expect.objectContaining({ room: "billing", observation_count: 1, reason: "sparse_room" }),
      expect.objectContaining({ room: "security", observation_count: 2, reason: "sparse_room" }),
    ]));
    expect(result.knowledge_gaps.map(g => g.room)).not.toContain("auth");
  });

  it("9.7 returns cached topology on subsequent calls and recomputes on forceRefresh", async () => {
    await saveMany(h.store, [makeRawObs(), makeRawObs({ topic_key: "config/a" })]);

    const first = await h.topology.compute("v05-project");
    const second = await h.topology.compute("v05-project");
    const forced = await h.topology.compute("v05-project", true);

    expect(second).toBe(first);
    expect(forced).not.toBe(first);
    expect(forced.total_observations).toBe(first.total_observations);
  });

  it("9.8 updates observation project_centrality and saliency from room centrality", async () => {
    const auth = makeRawObs({ room: "auth", topic_key: "auth/a", saliency: 0.5, project_centrality: 0 });
    await h.store.save(auth);

    await h.topology.updateProjectCentrality([auth], new Map([["auth", 0.8]]), false);
    const updated = await h.store.getById(auth.id);

    expect(updated?.project_centrality).toBeCloseTo(0.8, 5);
    expect(updated?.saliency).toBeCloseTo(0.59, 5);
  });
});

describe("AutomaticBeliefFormation and MemoryNavigator — v0.5", () => {
  it("9.9 auto-forms a belief when threshold conditions are met", async () => {
    const { core, store } = buildTestCore();
    const oldEnough = Date.now() - 8 * 24 * 60 * 60 * 1000;
    const observations = Array.from({ length: 5 }, (_, i) => makeRawObs({
      title: `Auth evidence ${i}`,
      content: "auth uses JWT with rotating signing keys",
      room: "auth",
      topic_key: `auth/evidence-${i}`,
      saliency: 0.7,
      created_at: oldEnough + i,
    }));
    await saveMany(store, observations);

    const beliefs = await core.mem_find_beliefs("v05-project");

    expect(beliefs).toHaveLength(1);
    expect(beliefs[0]?.evidence_ids).toHaveLength(5);
    expect(await store.listBeliefs("v05-project", 0)).toHaveLength(1);
  });

  it("9.10 reinforces belief confidence when a confirming evidence observation is seen", async () => {
    const { core, store } = buildTestCore();
    const evidence = makeRawObs({ room: "auth", topic_key: "auth/evidence", saliency: 0.7 });
    await store.save(evidence);
    await store.saveBelief({
      id: "belief-1",
      project: "v05-project",
      statement: "auth uses JWT",
      confidence: 0.7,
      evidence_ids: [evidence.id],
      contradicted_by: [],
      pinned: false,
      created_at: Date.now(),
      updated_at: Date.now(),
      deleted_at: null,
    });

    await core.reinforceBeliefForObservation(evidence.id);
    const reinforced = await store.getBelief("belief-1");

    expect(reinforced?.confidence).toBeCloseTo(0.75, 5);
  });

  it("9.11 decays belief confidence when evidence is contradicted", async () => {
    const { core, store } = buildTestCore();
    const evidence = makeRawObs({ title: "JWT decision", content: "auth uses JWT" });
    const contradicting = makeRawObs({ title: "OAuth decision", content: "auth uses OAuth" });
    await saveMany(store, [evidence, contradicting]);
    await store.saveBelief({
      id: "belief-1",
      project: "v05-project",
      statement: "auth uses JWT",
      confidence: 0.8,
      evidence_ids: [evidence.id],
      contradicted_by: [],
      pinned: false,
      created_at: Date.now(),
      updated_at: Date.now(),
      deleted_at: null,
    });

    await core.mem_judge({
      winner_id: contradicting.id,
      loser_id: evidence.id,
      reason: "OAuth replaces JWT for this test",
      relation_type: "contradicts",
    });
    const decayed = await store.getBelief("belief-1");

    expect(decayed?.confidence).toBeCloseTo(0.7, 5);
    expect(decayed?.contradicted_by).toContain(contradicting.id);
  });

  it("9.12 navigator answers structural topic questions", async () => {
    const { core, store } = buildTestCore();
    await saveMany(store, [
      makeRawObs({ room: "auth", topic_key: "auth/a" }),
      makeRawObs({ room: "auth", topic_key: "auth/b" }),
      makeRawObs({ room: "billing", topic_key: "billing/a" }),
    ]);

    const result = await core.mem_navigate("v05-project", "what are the main topics?") as {
      matched_intent: string;
      data: Array<{ room: string; frequency: number; centrality: number }>;
    };

    expect(result.matched_intent).toBe("main topics");
    expect(result.data.map(t => t.room)).toEqual(expect.arrayContaining(["auth", "billing"]));
    expect(result.data.find(t => t.room === "auth")?.frequency).toBeCloseTo(2 / 3, 5);
  });

  it("9.13 navigator answers why/rationale questions with provenance and confidence", async () => {
    const { core, store } = buildTestCore();
    const decision = makeRawObs({ title: "Use JWT", type: "decision", content: "Use JWT for auth" });
    const rationale = makeRawObs({ title: "OAuth2 latency", type: "rationale", content: "OAuth2 adds latency" });
    await saveMany(store, [decision, rationale]);
    await store.saveRelation({
      source_id: rationale.id,
      target_id: decision.id,
      type: "rationale_for",
      strength: 1.0,
      evidence: "manual rationale",
      created_at: Date.now(),
      provenance: "USER",
      confidence: 1.0,
      extractor: "manual",
    });

    const result = await core.mem_navigate("v05-project", "why JWT?", { target: decision.id }) as {
      matched_intent: string;
      data: { chain: Array<{ observation: { id: string }; relation_provenance: string; relation_confidence: number }> };
    };

    expect(result.matched_intent).toBe("why");
    expect(result.data.chain).toEqual(expect.arrayContaining([
      expect.objectContaining({
        observation: expect.objectContaining({ id: rationale.id }),
        relation_provenance: "USER",
        relation_confidence: 1.0,
      }),
    ]));
  });
});

describe("Edge provenance, enrichment, and rationale — v0.5", () => {
  it("9.14 enrichment re-scores inferred relation confidence and promotes strong relations", async () => {
    const { store, vectors, embedder } = buildTestCore();
    const topology = new ProjectTopology(store, vectors);
    const enrichment = new GraphEnrichmentPipeline(store, vectors, embedder, topology);
    const a = makeRawObs({ title: "A", content: "same semantic evidence", room: "auth" });
    const b = makeRawObs({ title: "B", content: "same semantic evidence", room: "auth" });
    await saveMany(store, [a, b]);
    await store.saveRelation({
      source_id: a.id,
      target_id: b.id,
      type: "related",
      strength: 0.7,
      evidence: "old inferred relation",
      created_at: Date.now(),
      provenance: "INFERRED",
      confidence: 0.7,
      extractor: "auto-similarity",
    });

    const result = await enrichment.rescoreInferredRelations("v05-project");
    const rescored = (await store.getRelations(a.id))[0];

    expect(result.promoted).toBe(1);
    expect(rescored?.provenance).toBe("EXTRACTED");
    expect(rescored?.confidence).toBeGreaterThanOrEqual(0.9);
  });

  it("9.15 USER relations created by mem_judge have confidence 1.0", async () => {
    const { core, store } = buildTestCore();
    const a = makeRawObs({ title: "Winner" });
    const b = makeRawObs({ title: "Loser" });
    await saveMany(store, [a, b]);

    await core.mem_judge({
      winner_id: a.id,
      loser_id: b.id,
      reason: "manual relation",
      relation_type: "related",
    });
    const relation = (await store.getRelations(a.id))[0];

    expect(relation?.provenance).toBe("USER");
    expect(relation?.confidence).toBe(1.0);
    expect(relation?.extractor).toBe("manual");
  });

  it("9.16 auto-detected EXTRACTED relations have confidence >= 0.90", async () => {
    const { core, store, scheduler } = buildTestCore();
    await core.mem_save({
      title: "Auth A",
      type: "architecture",
      content: "auth uses JWT with rotating signing keys",
      topic_key: "auth/a",
      project: "v05-project",
      session_id: "sess-1",
    });
    await scheduler.flush();
    const savedA = (await store.getAll({ project: "v05-project" }))[0]!;

    await core.mem_save({
      title: "Auth B",
      type: "architecture",
      content: "auth uses JWT with rotating signing keys",
      topic_key: "auth/b",
      project: "v05-project",
      session_id: "sess-1",
    });
    await scheduler.flush();

    const relation = (await store.getRelations(savedA.id)).find(r => r.provenance === "EXTRACTED");
    expect(relation?.confidence).toBeGreaterThanOrEqual(0.9);
    expect(relation?.extractor).toBe("auto-similarity");
  });

  it("9.17 INFERRED relations have confidence between 0.70 and 0.90", async () => {
    const { core, store } = buildTestCore();
    const a = makeRawObs({ title: "A", content: "auth uses JWT" });
    const b = makeRawObs({ title: "B", content: "billing uses invoices" });
    await saveMany(store, [a, b]);

    await core.mem_compare(a.id, b.id);
    const relation = (await store.getRelations(a.id)).find(r => r.extractor === "compare");

    expect(relation?.provenance).toBe("INFERRED");
    expect(relation?.confidence).toBeGreaterThanOrEqual(0.7);
    expect(relation?.confidence).toBeLessThanOrEqual(0.9);
  });

  it("9.18 filters AMBIGUOUS relations when excludeAmbiguous=true", async () => {
    const { store, vectors, embedder } = buildTestCore();
    const retriever = new GraphRetriever(store, vectors, embedder);
    const anchor = makeRawObs({ title: "Anchor" });
    const ambiguous = makeRawObs({ title: "Ambiguous neighbor" });
    await saveMany(store, [anchor, ambiguous]);
    await store.saveRelation({
      source_id: anchor.id,
      target_id: ambiguous.id,
      type: "related",
      strength: 1.0,
      evidence: "weak extractor",
      created_at: Date.now(),
      provenance: "AMBIGUOUS",
      confidence: 0.4,
      extractor: "weak-test",
    });

    const results = await retriever.expand([anchor], 1, 0, { excludeAmbiguous: true });

    expect(results).toHaveLength(0);
  });

  it("9.19 creates rationale_for relation when explicit rationale is provided", async () => {
    const { core, store, scheduler } = buildTestCore();
    const result = await core.mem_save({
      title: "Use JWT",
      type: "decision",
      content: "Use JWT for auth",
      rationale: "OAuth2 adds latency",
      topic_key: "decision/jwt",
      project: "v05-project",
      session_id: "sess-1",
    });
    await scheduler.flush();

    const relations = await store.getRelations(result.id);
    const rationaleRelation = relations.find(r => r.type === "rationale_for");
    const rationaleObs = rationaleRelation ? await store.getById(rationaleRelation.source_id) : null;

    expect(rationaleRelation).toEqual(expect.objectContaining({
      target_id: result.id,
      provenance: "USER",
      confidence: 1.0,
      extractor: "manual",
    }));
    expect(rationaleObs?.type).toBe("rationale");
  });

  it("9.20 does not extract rationale by default without extract_rationale=true", async () => {
    const { core, store, scheduler } = buildTestCore();
    const result = await core.mem_save({
      title: "Use JWT",
      type: "decision",
      content: "Use JWT because OAuth2 adds latency",
      topic_key: "decision/jwt",
      project: "v05-project",
      session_id: "sess-1",
    });
    await scheduler.flush();

    expect((await store.getRelations(result.id)).filter(r => r.type === "rationale_for")).toHaveLength(0);
    expect((await store.getAll({ project: "v05-project" })).filter(o => o.type === "rationale")).toHaveLength(0);
  });

  it("9.21 pattern rationale extraction creates an INFERRED relation when opt-in", async () => {
    const { core, store, scheduler } = buildTestCore();
    const result = await core.mem_save({
      title: "Use JWT",
      type: "decision",
      content: "Use JWT because OAuth2 adds latency",
      extract_rationale: true,
      topic_key: "decision/jwt",
      project: "v05-project",
      session_id: "sess-1",
    });
    await scheduler.flush();

    const rationaleRelation = (await store.getRelations(result.id)).find(r => r.type === "rationale_for");

    expect(rationaleRelation?.provenance).toBe("INFERRED");
    expect(rationaleRelation?.confidence).toBeGreaterThanOrEqual(0.7);
    expect(rationaleRelation?.extractor).toBe("pattern-regex");
  });

  it("9.22 rationale contradiction triggers extra confidence decay", async () => {
    const { core, store } = buildTestCore();
    const evidence = makeRawObs({ title: "Use JWT", type: "decision", content: "Use JWT for auth" });
    const rationale = makeRawObs({ title: "OAuth2 latency", type: "rationale", content: "OAuth2 adds latency" });
    const contradicting = makeRawObs({ title: "OAuth2 latency disproven", content: "OAuth2 latency is acceptable" });
    await saveMany(store, [evidence, rationale, contradicting]);
    await store.saveRelation({
      source_id: rationale.id,
      target_id: evidence.id,
      type: "rationale_for",
      strength: 1.0,
      evidence: "manual rationale",
      created_at: Date.now(),
      provenance: "USER",
      confidence: 1.0,
      extractor: "manual",
    });
    await store.saveRelation({
      source_id: contradicting.id,
      target_id: rationale.id,
      type: "contradicts",
      strength: 1.0,
      evidence: "rationale contradicted",
      created_at: Date.now(),
      provenance: "USER",
      confidence: 1.0,
      extractor: "manual",
    });
    await store.saveBelief({
      id: "belief-1",
      project: "v05-project",
      statement: "auth uses JWT",
      confidence: 0.8,
      evidence_ids: [evidence.id],
      contradicted_by: [],
      pinned: false,
      created_at: Date.now(),
      updated_at: Date.now(),
      deleted_at: null,
    });

    await core.mem_judge({
      winner_id: contradicting.id,
      loser_id: evidence.id,
      reason: "evidence challenged after rationale contradicted",
      relation_type: "contradicts",
    });
    const decayed = await store.getBelief("belief-1");

    expect(decayed?.confidence).toBeCloseTo(0.6, 5);
    expect(decayed?.contradicted_by).toContain(contradicting.id);
  });
});
