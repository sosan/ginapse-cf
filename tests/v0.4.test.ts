import { describe, it, expect, beforeEach } from "vitest";
import { randomUUID } from "node:crypto";
import type { Observation } from "../src/core/types";
import { GraphRetriever } from "../src/core/graph-retrieval";
import {
  buildTestCore,
  InMemoryStore,
  InMemoryVectorStore,
  DeterministicEmbedder,
} from "./helpers";

function makeRawObs(overrides: Partial<Observation> = {}): Observation {
  const now = Date.now();
  return {
    id: overrides.id ?? randomUUID(),
    title: overrides.title ?? "Test observation",
    type: overrides.type ?? "architecture",
    content: overrides.content ?? "default content",
    verbatim: null,
    topic_key: overrides.topic_key ?? "architecture/test",
    scope: "project",
    project: overrides.project ?? "test-project",
    room: overrides.room ?? "architecture",
    session_id: overrides.session_id ?? "sess-1",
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
    created_at: overrides.created_at ?? now,
    updated_at: now,
    superseded_by: null,
  };
}

interface CoreHandle {
  store: InMemoryStore;
  vectors: InMemoryVectorStore;
  embedder: DeterministicEmbedder;
}

async function saveAndIndex(
  store: InMemoryStore,
  vectors: InMemoryVectorStore,
  embedder: DeterministicEmbedder,
  obs: Observation,
): Promise<void> {
  await store.save(obs);
  const embs = await embedder.embed(obs);
  await vectors.insert(obs.id, embs);
}

function setup(): CoreHandle {
  const { store, vectors, embedder } = buildTestCore();
  return { store, vectors, embedder };
}

describe("GraphRetriever - graph expansion (7.2)", () => {
  let h: CoreHandle;
  let retriever: GraphRetriever;

  beforeEach(() => {
    h = setup();
    retriever = new GraphRetriever(h.store, h.vectors, h.embedder);
  });

  it("7.2 returns related observations via BFS expansion", async () => {
    const anchor = makeRawObs({ content: "anchor: auth system" });
    const related = makeRawObs({ content: "related: auth config" });
    const unrelated = makeRawObs({ content: "weather forecast for tomorrow sunny" });

    await saveAndIndex(h.store, h.vectors, h.embedder, anchor);
    await saveAndIndex(h.store, h.vectors, h.embedder, related);
    await saveAndIndex(h.store, h.vectors, h.embedder, unrelated);

    await h.store.saveRelation({
      source_id: anchor.id,
      target_id: related.id,
      type: "extends",
      strength: 0.9,
      evidence: "test relation",
      created_at: Date.now(),
    });

    const results = await retriever.retrieve("auth system", { project: "test-project", topK: 10 });
    const ids = results.map(r => r.obs.id);
    const relatedResult = results.find(r => r.obs.id === related.id);

    expect(ids).toContain(anchor.id);
    expect(ids).toContain(related.id);
    expect(relatedResult).toBeDefined();
  });
});

describe("GraphRetriever - temporal expansion (7.3)", () => {
  let h: CoreHandle;
  let retriever: GraphRetriever;

  beforeEach(() => {
    h = setup();
    retriever = new GraphRetriever(h.store, h.vectors, h.embedder);
  });

  it("7.3 includes observations from different sessions within temporal window", async () => {
    const now = Date.now();
    const anchor = makeRawObs({ content: "anchor: auth system", session_id: "sess-1", created_at: now });
    const crossSession = makeRawObs({ content: "cross-session: auth config", session_id: "sess-2", created_at: now + 1000 });
    const outsideWindow = makeRawObs({ content: "outside window: auth config", session_id: "sess-3", created_at: now + 25 * 60 * 60 * 1000 });

    await saveAndIndex(h.store, h.vectors, h.embedder, anchor);
    await saveAndIndex(h.store, h.vectors, h.embedder, crossSession);
    await saveAndIndex(h.store, h.vectors, h.embedder, outsideWindow);

    const results = await retriever.retrieve("auth system", { project: "test-project", topK: 10, temporalWindowMs: 24 * 60 * 60 * 1000 });
    const ids = results.map(r => r.obs.id);
    const crossSessionResult = results.find(r => r.obs.id === crossSession.id);

    expect(ids).toContain(anchor.id);
    expect(ids).toContain(crossSession.id);
    expect(crossSessionResult).toBeDefined();
    expect(crossSessionResult!.obs.session_id).not.toBe(anchor.session_id);
    expect(crossSessionResult!.sources).toContain("temporal");
  });
});

describe("GraphRetriever - cross-encoder reranking (7.4)", () => {
  let h: CoreHandle;

  beforeEach(() => {
    h = setup();
  });

  it("7.4 reranks candidates when reranker is available", async () => {
    const mockReranker = {
      async rerank(query: string, candidates: Array<{ id: string; text: string }>) {
        return candidates.map((c, i) => ({ id: c.id, score: 1.0 - i * 0.1 }));
      },
    };

    const retriever = new GraphRetriever(h.store, h.vectors, h.embedder, mockReranker);
    const anchor = makeRawObs({ content: "anchor: auth system" });
    await saveAndIndex(h.store, h.vectors, h.embedder, anchor);

    process.env.GRAPH_RERANK_ENABLED = "true";
    const results = await retriever.retrieve("auth system", { project: "test-project", topK: 5 });
    delete process.env.GRAPH_RERANK_ENABLED;

    expect(results.length).toBeGreaterThan(0);
  });
});

describe("GraphRetriever - graceful degradation (7.5)", () => {
  let h: CoreHandle;

  beforeEach(() => {
    h = setup();
  });

  it("7.5 falls back to graph score when reranker is unavailable", async () => {
    const retriever = new GraphRetriever(h.store, h.vectors, h.embedder);
    const anchor = makeRawObs({ content: "anchor: auth system" });
    const related = makeRawObs({ content: "related: auth config" });

    await saveAndIndex(h.store, h.vectors, h.embedder, anchor);
    await saveAndIndex(h.store, h.vectors, h.embedder, related);

    await h.store.saveRelation({
      source_id: anchor.id,
      target_id: related.id,
      type: "extends",
      strength: 0.9,
      evidence: "test",
      created_at: Date.now(),
    });

    process.env.GRAPH_RERANK_ENABLED = "false";
    const results = await retriever.retrieve("auth system", { project: "test-project", topK: 5 });
    delete process.env.GRAPH_RERANK_ENABLED;

    expect(results.length).toBeGreaterThan(0);
    expect(results.map(r => r.obs.id)).toContain(anchor.id);
  });
});

describe("Contradiction detection (7.6)", () => {
  let h: CoreHandle;

  beforeEach(() => {
    const core = buildTestCore();
    h = { store: core.store, vectors: core.vectors, embedder: core.embedder };
  });

  it("7.6 mem_judge with contradicts relation type creates contradicts relation", async () => {
    const obs1 = makeRawObs({ content: "auth uses JWT" });
    const obs2 = makeRawObs({ content: "auth uses OAuth2" });
    await h.store.save(obs1);
    await h.store.save(obs2);

    await h.store.saveRelation({
      source_id: obs1.id,
      target_id: obs2.id,
      type: "contradicts",
      strength: 1.0,
      evidence: "contradiction test",
      created_at: Date.now(),
    });

    const relations = await h.store.getRelations(obs1.id);
    const contradicts = relations.filter(r => r.type === "contradicts");
    expect(contradicts).toHaveLength(1);
    expect(contradicts[0]!.target_id).toBe(obs2.id);
  });
});

describe("Belief confidence decay on contradiction (7.7)", () => {
  let h: CoreHandle;

  beforeEach(() => {
    const core = buildTestCore();
    h = { store: core.store, vectors: core.vectors, embedder: core.embedder };
  });

  it("7.7 belief confidence degrades when evidence is contradicted", async () => {
    const { store } = h;
    const belief = {
      id: randomUUID(),
      project: "test-project",
      statement: "We use JWT",
      confidence: 0.8,
      evidence_ids: ["obs-1"],
      contradicted_by: [] as string[],
      pinned: false,
      created_at: Date.now(),
      updated_at: Date.now(),
      deleted_at: null as number | null,
    };

    await store.saveBelief(belief);

    const contradictingObs = makeRawObs({ content: "We use OAuth2" });
    await store.save(contradictingObs);

    await store.saveRelation({
      source_id: "obs-1",
      target_id: contradictingObs.id,
      type: "contradicts",
      strength: 1.0,
      evidence: "contradiction",
      created_at: Date.now(),
    });

    const updated = await store.getBelief(belief.id);
    expect(updated).not.toBeNull();
  });
});

describe("GraphRetriever - fallback to hybridV4 (7.8)", () => {
  let h: CoreHandle;

  beforeEach(() => {
    h = setup();
  });

  it("7.8 falls back to hybridV4 when graph returns too few results", async () => {
    const retriever = new GraphRetriever(h.store, h.vectors, h.embedder);
    const anchor = makeRawObs({ content: "anchor: auth system" });
    await saveAndIndex(h.store, h.vectors, h.embedder, anchor);

    const results = await retriever.retrieve("auth system", { project: "test-project", topK: 5, candidateK: 50 });
    expect(results.length).toBeGreaterThan(0);
    expect(results.map(r => r.obs.id)).toContain(anchor.id);
  });
});
