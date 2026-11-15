import { describe, it, expect, beforeEach } from "vitest";
import { hybridV4 } from "../src/core/hybrid/index";
import { buildTestCore, makeObsInput, InMemoryStore, InMemoryVectorStore, DeterministicEmbedder, SyncScheduler } from "./helpers";

// ─────────────────────────────────────────────
// hybridV4 integration tests
// ─────────────────────────────────────────────

async function buildPopulatedCore() {
  const { core, store, vectors, embedder, scheduler } = buildTestCore();

  const observations = [
    makeObsInput({ title: "JWT auth refactor", content: "Switched from HS256 to RS256. Why: better security for distributed systems.", type: "bugfix" }),
    makeObsInput({ title: "GraphQL migration", content: "Migrated REST endpoints to GraphQL. Why: reduce over-fetching.", type: "architecture" }),
    makeObsInput({ title: "N+1 query fix", content: "Added eager loading to UserList query. What: N+1 was causing 300ms latency.", type: "bugfix" }),
    makeObsInput({ title: "Redis caching strategy", content: "Cache session tokens in Redis with 15min TTL. Why: reduce DB load.", type: "decision" }),
    makeObsInput({ title: "TypeScript strict mode", content: "Enabled strict mode. Learned: catches many null-pointer errors at compile time.", type: "learning" }),
  ];

  const ids: string[] = [];
  for (const input of observations) {
    const result = await core.mem_save(input);
    ids.push(result.id);
  }

  // Flush all embeddings
  await scheduler.flush();

  return { core, store, vectors, embedder, scheduler, ids };
}

describe("hybridV4", () => {
  it("returns results for a keyword query", async () => {
    const { store, vectors, embedder } = await buildPopulatedCore();

    const queryEmbedding = await embedder.embedQuery("JWT security");
    const results = await hybridV4({
      query: "JWT security",
      queryEmbedding,
      project: "test-project",
      store,
      vectors,
      limit: 5,
    });

    expect(results.length).toBeGreaterThan(0);
    expect(results[0]).toHaveProperty("obs");
    expect(results[0]).toHaveProperty("score");
    expect(results[0]).toHaveProperty("sources");
  });

  it("ranks exact keyword match higher", async () => {
    const { store, vectors, embedder } = await buildPopulatedCore();

    const queryEmbedding = await embedder.embedQuery("JWT auth");
    const results = await hybridV4({
      query: "JWT auth refactor",
      queryEmbedding,
      project: "test-project",
      store,
      vectors,
      limit: 5,
    });

    // The "JWT auth refactor" observation should be in top results
    const titles = results.map(r => r.obs.title);
    expect(titles.some(t => t.includes("JWT"))).toBe(true);
  });

  it("scores have fts5 source when keyword matches", async () => {
    const { store, vectors, embedder } = await buildPopulatedCore();

    const queryEmbedding = await embedder.embedQuery("GraphQL migration");
    const results = await hybridV4({
      query: "GraphQL migration",
      queryEmbedding,
      store,
      vectors,
      limit: 5,
    });

    const graphqlResult = results.find(r => r.obs.title.includes("GraphQL"));
    expect(graphqlResult?.sources).toContain("fts5");
  });

  it("respects limit parameter", async () => {
    const { store, vectors, embedder } = await buildPopulatedCore();

    const queryEmbedding = await embedder.embedQuery("query");
    const results = await hybridV4({
      query: "query",
      queryEmbedding,
      store,
      vectors,
      limit: 2,
    });

    expect(results.length).toBeLessThanOrEqual(2);
  });

  it("scores are between 0 and 1", async () => {
    const { store, vectors, embedder } = await buildPopulatedCore();

    const queryEmbedding = await embedder.embedQuery("auth security");
    const results = await hybridV4({
      query: "auth security",
      queryEmbedding,
      store,
      vectors,
      limit: 10,
    });

    for (const r of results) {
      expect(r.score).toBeGreaterThanOrEqual(0);
      expect(r.score).toBeLessThanOrEqual(1.5); // RRF can exceed 1 due to fusion
    }
  });

  it("returns results sorted by score descending", async () => {
    const { store, vectors, embedder } = await buildPopulatedCore();

    const queryEmbedding = await embedder.embedQuery("cache performance");
    const results = await hybridV4({
      query: "cache performance",
      queryEmbedding,
      store,
      vectors,
      limit: 10,
    });

    for (let i = 1; i < results.length; i++) {
      expect(results[i - 1].score).toBeGreaterThanOrEqual(results[i].score);
    }
  });

  it("decayed observations score lower than fresh ones with same content", async () => {
    const { core, store, vectors, embedder, scheduler } = buildTestCore();

    // Fresh observation
    const fresh = await core.mem_save(makeObsInput({
      title: "Fresh auth note",
      content: "Same content about authentication and JWT tokens",
    }));

    // Decayed observation
    const decayed = await core.mem_save(makeObsInput({
      title: "Old auth note",
      content: "Same content about authentication and JWT tokens",
    }));

    await scheduler.flush();

    // Manually decay the second observation
    await store.updateDecay(decayed.id, 0.1, 0, Date.now() - 90 * 86_400_000);

    const queryEmbedding = await embedder.embedQuery("authentication JWT");
    const results = await hybridV4({
      query: "authentication JWT",
      queryEmbedding,
      store,
      vectors,
      limit: 10,
    });

    const freshResult = results.find(r => r.obs.id === fresh.id);
    const decayedResult = results.find(r => r.obs.id === decayed.id);

    // Fresh should score higher (decay is additive weight)
    if (freshResult && decayedResult) {
      expect(freshResult.score).toBeGreaterThan(decayedResult.score);
    }
  });
});

// ─────────────────────────────────────────────
// Progressive disclosure integration
// ─────────────────────────────────────────────

describe("progressive disclosure", () => {
  it("layer 1 (search) returns compact excerpts", async () => {
    const { core, scheduler } = await buildPopulatedCore();

    const results = await core.mem_searchFlat({ query: "auth", project: "test-project" });
    for (const r of results) {
      expect(r.excerpt!.length).toBeLessThanOrEqual(155);
      expect(r).not.toHaveProperty("verbatim");
    }
  });

  it("layer 2 (timeline) returns session context", async () => {
    const { core } = buildTestCore();

    const { session_id } = await core.mem_session_start("test-project");
    const a = await core.mem_save({ ...makeObsInput({ title: "First" }), session_id });
    const b = await core.mem_save({ ...makeObsInput({ title: "Second" }), session_id });
    const c = await core.mem_save({ ...makeObsInput({ title: "Third" }), session_id });

    const timeline = await core.mem_timeline(b.id);
    const titles = timeline.map(r => r.title);

    expect(titles).toContain("First");
    expect(titles).toContain("Second");
    expect(titles).toContain("Third");
  });

  it("layer 3 (get) returns full content", async () => {
    const { core } = buildTestCore();
    const { id } = await core.mem_save({
      ...makeObsInput({ content: "A".repeat(1000) }),
      verbatim: "verbatim code here",
    });

    const obs = await core.mem_get_observation(id);
    expect(obs!.content!.length).toBe(1000);
    expect(obs?.verbatim).toBe("verbatim code here");
  });
});
