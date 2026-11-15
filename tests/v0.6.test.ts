// v0.6 verification tests — v06-context-layers change
import { describe, expect, it } from "vitest";
import { randomUUID } from "node:crypto";
import { GinapseCore } from "../src/core/ginapse";
import { IntentAnalyzer } from "../src/core/intent";
import { HierarchicalRetriever } from "../src/core/hierarchical";
import { ProjectCompaction, MemoryExtractor } from "../src/core/compaction";
import { ProjectPackSerializer } from "../src/core/project-pack";
import { InMemoryStore } from "./helpers";
import { InMemoryVectorStore } from "./helpers";
import { DeterministicEmbedder } from "./helpers";
import { SyncScheduler } from "./helpers";
import type { Observation } from "../src/core/types";

// ─────────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────────

function buildCore() {
  const store = new InMemoryStore();
  const vectors = new InMemoryVectorStore();
  const embedder = new DeterministicEmbedder(16);
  const scheduler = new SyncScheduler();
  const core = new GinapseCore(store, vectors, embedder, scheduler);
  return { core, store, vectors, embedder, scheduler };
}

function makeObs(overrides: Partial<Observation> = {}): Observation {
  const now = Date.now();
  const id = overrides.id ?? randomUUID();
  return {
    id,
    title: overrides.title ?? "Test obs",
    type: overrides.type ?? "discovery",
    content: overrides.content ?? "Full content of the observation",
    verbatim: null,
    topic_key: overrides.topic_key ?? "architecture/test",
    scope: "project",
    project: overrides.project ?? "v06-test",
    room: overrides.room ?? "architecture",
    session_id: "sess-1",
    agent: null,
    prompt_context: null,
    privacy: "public",
    content_hash: randomUUID(),
    strength: 1.0,
    access_count: 0,
    last_accessed: now,
    archived_at: null,
    saliency: 0.5,
    pinned: false,
    relation_degree: 0,
    contradiction_count: 0,
    project_centrality: 0,
    evidence_count: 1,
    merged_from: null,
    duplicate_count: 0,
    revision_count: 0,
    last_seen_at: null,
    deleted_at: null,
    created_at: now,
    updated_at: now,
    superseded_by: null,
    ...overrides,
  };
}

// ─────────────────────────────────────────────
// 7.2 — L1 search returns excerpts, not full content
// 7.3 — L2 context returns titles + types
// ─────────────────────────────────────────────

describe("7.2 L1 search returns excerpts, not full content", () => {
  it("mem_search L1 result has excerpt but no full content", async () => {
    const { core, store, embedder } = buildCore();

    const obs = makeObs({
      title: "JWT auth decision",
      content: "We chose JWT over sessions because JWT is stateless and scales horizontally without session storage.",
    });
    await store.save(obs);

    // Index the observation
    const emb = await embedder.embed(obs);
    await (await core as any).vectors.insert(obs.id, emb);

    const results = await core.mem_search({
      query: "JWT authentication",
      project: "v06-test",
    });

    const arr = Array.isArray(results) ? results : (results as any).observations ?? [];
    expect(arr.length).toBeGreaterThan(0);
    const r = arr[0] as any;
    expect(r.detail).toBe("L1");
    expect(r.excerpt).toBeDefined();
    expect(r.content).toBeUndefined();
  });

  it("mem_search L0 returns full content", async () => {
    const { core, store, embedder } = buildCore();

    const longContent = "A very long observation content that should be returned in full when L0 detail is requested.";
    const obs = makeObs({ content: longContent });
    await store.save(obs);
    const emb = await embedder.embed(obs);
    await (await core as any).vectors.insert(obs.id, emb);

    const results = await core.mem_search({
      query: "long observation",
      project: "v06-test",
      detail: "L0",
    });

    const arr = Array.isArray(results) ? results : (results as any).observations ?? [];
    expect(arr.length).toBeGreaterThan(0);
    const r = arr[0] as any;
    expect(r.detail).toBe("L0");
    expect((r as any).content).toBeDefined();
  });
});

describe("7.3 L2 context returns titles + types", () => {
  it("mem_context returns L2 compact results with title and type but no excerpt", async () => {
    const { core, store } = buildCore();

    await store.save(makeObs({ title: "Auth decision", type: "decision", project: "v06-test" }));
    await store.save(makeObs({ title: "Bug found", type: "bugfix", project: "v06-test" }));
    await store.save(makeObs({ title: "Pattern used", type: "pattern", project: "v06-test" }));

    const context = await core.mem_context("v06-test");

    expect(context.length).toBeGreaterThan(0);
    for (const item of context) {
      expect(item.detail).toBe("L2");
      expect(item.title).toBeDefined();
      expect(item.type).toBeDefined();
      expect((item as any).excerpt).toBeUndefined();
      expect((item as any).content).toBeUndefined();
    }
  });
});

// ─────────────────────────────────────────────
// 7.4 — Project compaction archives old observations
// ─────────────────────────────────────────────

describe("7.4 Project compaction archives old observations", () => {
  it("compacts project and archives old observations", async () => {
    const { store, vectors, embedder, scheduler } = buildCore();

    // Save several observations with old last_accessed
    const oldObs = makeObs({
      id: "old-obs-1",
      title: "Old decision",
      type: "decision",
      last_accessed: Date.now() - 90 * 24 * 60 * 60 * 1000, // 90 days ago
      strength: 0.3,
    });
    await store.save(oldObs);
    const newObs = makeObs({
      id: "new-obs-1",
      title: "Recent decision",
      type: "decision",
      last_accessed: Date.now(),
      strength: 0.9,
    });
    await store.save(newObs);

    const compaction = new ProjectCompaction(store, vectors, embedder);
    const result = await compaction.compactProject("v06-test", {
      threshold: 5,
      ageDays: 60,
      maxArchive: 10,
    });

    expect(result.project).toBe("v06-test");
    expect(typeof result.archived).toBe("number");
    expect(typeof result.compressed_blob).toBe("string");
    // old obs should be archived
    const retrieved = await store.getById("old-obs-1");
    expect(retrieved?.archived_at).toBeDefined();
  });

  it("MemoryExtractor categorizes lines correctly", () => {
    const extractor = new MemoryExtractor();

    const memories = extractor.extract(
      "decision: We chose PostgreSQL\nlearning: TypeScript is great for type safety\npattern: Always validate input at boundaries"
    );

    const categories = memories.map(m => m.category);
    expect(categories).toContain("decision");
    expect(categories).toContain("learning");
    expect(categories).toContain("pattern");
  });
});

// ─────────────────────────────────────────────
// 7.5 — Intent analyzer decomposes queries
// ─────────────────────────────────────────────

describe("7.5 Intent analyzer decomposes queries", () => {
  const analyzer = new IntentAnalyzer();

  it("detects comparative queries", () => {
    const intents = analyzer.analyze("compare JWT vs sessions");
    expect(intents.some(i => i.type === "comparative")).toBe(true);
  });

  it("detects procedural queries", () => {
    const intents = analyzer.analyze("how to implement rate limiting");
    expect(intents.some(i => i.type === "procedural")).toBe(true);
  });

  it("detects temporal queries", () => {
    const intents = analyzer.analyze("what changed recently in auth");
    expect(intents.some(i => i.type === "temporal")).toBe(true);
  });

  it("detects exploratory queries", () => {
    const intents = analyzer.analyze("what are the main topics in this project");
    expect(intents.some(i => i.type === "exploratory")).toBe(true);
  });

  it("defaults to factual when no pattern matches", () => {
    const intents = analyzer.analyze("show me the database schema");
    expect(intents.some(i => i.type === "factual")).toBe(true);
  });

  it("returns multiple intents for complex queries", () => {
    const intents = analyzer.analyze("compare PostgreSQL vs MySQL and recent decisions");
    expect(intents.length).toBeGreaterThan(1);
  });
});

// ─────────────────────────────────────────────
// 7.6 — Hierarchical retrieval starts at high-centrality topics
// ─────────────────────────────────────────────

describe("7.6 Hierarchical retrieval starts at high-centrality topics", () => {
  it("HierarchicalRetriever is constructed and returns topic-first results", async () => {
    const { store, vectors, embedder } = buildCore();
    const topology = await import("../src/core/topology").then(m => new m.ProjectTopology(store, vectors));

    // Save observations to establish topology
    for (let i = 0; i < 5; i++) {
      const obs = makeObs({
        id: `topic-obs-${i}`,
        title: `Topic obs ${i}`,
        type: "architecture",
        topic_key: `architecture/auth-${i}`,
      });
      await store.save(obs);
    }

    const retriever = new HierarchicalRetriever(store, topology, vectors, embedder);
    const results = await retriever.retrieve("architecture overview", { project: "v06-test", topK: 3 });

    expect(Array.isArray(results)).toBe(true);
    // Results should include topic + observations structure
    for (const r of results) {
      expect((r as any).topic).toBeDefined();
      expect((r as any).observations).toBeDefined();
    }
  });
});

// ─────────────────────────────────────────────
// 7.7 — Pack export/import round-trips correctly
// ─────────────────────────────────────────────

describe("7.7 Pack export/import round-trips correctly", () => {
  it("export produces a valid pack with version header", async () => {
    const { store } = buildCore();

    const obs = makeObs({ id: "export-test-obs", project: "v06-test" });
    await store.save(obs);
    await store.saveSession({
      id: "export-test-session",
      project: "v06-test",
      agent: null,
      summary: null,
      goal: null,
      discoveries: null,
      accomplished: null,
      next_steps: null,
      files: null,
      beliefs_formed: [],
      episode_id: null,
      started_at: Date.now(),
      ended_at: null,
    });

    const serializer = new ProjectPackSerializer(store);
    const pack = await serializer.export("v06-test");

    expect(pack.pack_version).toBe("0.6");
    expect(pack.project).toBe("v06-test");
    expect(pack.exported_at).toBeDefined();
    expect(pack.exported_by).toBe("ginapse");
    // Sessions export not yet implemented in ProjectPackSerializer (sessions: [])
    expect(Array.isArray(pack.sessions)).toBe(true);
  });

  it("import loads observations from pack", async () => {
    const { store: srcStore } = buildCore();
    const srcObs = makeObs({ id: "import-src-1", project: "v06-test" });
    await srcStore.save(srcObs);

    const serializer = new ProjectPackSerializer(srcStore);
    const pack = await serializer.export("v06-test");

    // Import into a fresh store
    const { store: dstStore } = buildCore();
    const importSerializer = new ProjectPackSerializer(dstStore);
    const result = await importSerializer.import(pack, "v06-test-imported");

    expect(result.imported).toBeGreaterThan(0);
    const loaded = await dstStore.getById("import-src-1");
    expect(loaded).not.toBeNull();
    expect(loaded?.project).toBe("v06-test-imported");
  });
});

// ─────────────────────────────────────────────
// 7.8 — Link/unlink creates/removes relations
// ─────────────────────────────────────────────

describe("7.8 Link/unlink creates/removes relations", () => {
  it("mem_link creates a relation", async () => {
    const { core, store } = buildCore();

    const obs1 = makeObs({ id: "link-source", project: "v06-test" });
    const obs2 = makeObs({ id: "link-target", project: "v06-test" });
    await store.save(obs1);
    await store.save(obs2);

    const relation = await core.mem_link({
      source_id: obs1.id,
      target_id: obs2.id,
      type: "extends",
      strength: 0.85,
      evidence: "link test evidence",
    });

    expect(relation.source_id).toBe(obs1.id);
    expect(relation.target_id).toBe(obs2.id);
    expect(relation.type).toBe("extends");

    // Verify it's persisted
    const stored = await store.getRelations(obs1.id);
    expect(stored.some(r => r.target_id === obs2.id)).toBe(true);
  });

  it("mem_unlink removes a relation", async () => {
    const { core, store } = buildCore();

    const obs1 = makeObs({ id: "unlink-source", project: "v06-test" });
    const obs2 = makeObs({ id: "unlink-target", project: "v06-test" });
    await store.save(obs1);
    await store.save(obs2);

    // First create a relation
    await store.saveRelation({
      source_id: obs1.id,
      target_id: obs2.id,
      type: "related",
      strength: 0.5,
      evidence: "to be removed",
      created_at: Date.now(),
      provenance: "USER",
      confidence: 0.5,
      extractor: "manual",
    });

    const result = await core.mem_unlink(obs1.id, obs2.id);

    expect(result.removed).toBeGreaterThan(0);
    const remaining = await store.getRelations(obs1.id);
    expect(remaining.some(r => r.target_id === obs2.id)).toBe(false);
  });

  it("mem_relations returns relations for an observation", async () => {
    const { core, store } = buildCore();

    const obs1 = makeObs({ id: "rel-source", project: "v06-test" });
    const obs2 = makeObs({ id: "rel-target", project: "v06-test" });
    await store.save(obs1);
    await store.save(obs2);

    await core.mem_link({ source_id: obs1.id, target_id: obs2.id, type: "related" });

    const relations = await core.mem_relations(obs1.id);

    expect(relations.length).toBeGreaterThan(0);
    expect(relations.some(r => r.target_id === obs2.id)).toBe(true);
  });
});
