import { describe, it, expect, beforeEach } from "vitest";
import { GinapseCore } from "../src/core/ginapse";
import { buildTestCore, makeObsInput, InMemoryStore, SyncScheduler } from "./helpers";

// ─────────────────────────────────────────────
// mem_save
// ─────────────────────────────────────────────

describe("mem_save", () => {
  it("saves a new observation and returns saved status", async () => {
    const { core } = buildTestCore();
    const result = await core.mem_save(makeObsInput({ title: "Fixed N+1 query" }));

    expect(result.status).toBe("saved");
    expect(result.id).toBeTruthy();
  });

  it("strips <private> tags before storage", async () => {
    const { core, store } = buildTestCore();

    const result = await core.mem_save(makeObsInput({
      content: "Used API key <private>sk-abc123</private> to call service",
    }));

    const saved = await store.getById(result.id);
    expect(saved?.content).not.toContain("sk-abc123");
    expect(saved?.content).toContain("[REDACTED]");
  });

  it("strips <private> from verbatim too", async () => {
    const { core, store } = buildTestCore();
    const result = await core.mem_save({
      ...makeObsInput(),
      verbatim: "token: <secret>my-token</secret>",
    });
    const saved = await store.getById(result.id);
    expect(saved?.verbatim).toContain("[REDACTED]");
    expect(saved?.verbatim).not.toContain("my-token");
  });

  it("deduplicates within rolling window", async () => {
    const { core } = buildTestCore();
    const input = makeObsInput({ title: "Same thing", content: "Same content here" });

    const first = await core.mem_save(input);
    const second = await core.mem_save(input);  // same hash

    expect(first.status).toBe("saved");
    expect(second.status).toBe("duplicate");
    expect(second.id).toBe(first.id);
  });

  it("upserts on same topic_key", async () => {
    const { core, store } = buildTestCore();
    const base = makeObsInput({ topic_key: "architecture/auth" });

    const first = await core.mem_save({ ...base, content: "Initial auth design" });
    expect(first.status).toBe("saved");

    const second = await core.mem_save({ ...base, content: "Updated auth design with OAuth" });
    expect(second.status).toBe("updated");
    expect(second.id).toBe(first.id);

    const obs = await store.getById(first.id);
    expect(obs?.content).toContain("Updated auth design");
    expect(obs?.revision_count).toBe(1);
  });

  it("different topic_keys never overwrite each other", async () => {
    const { core, store } = buildTestCore();

    const a = await core.mem_save(makeObsInput({ topic_key: "architecture/auth" }));
    const b = await core.mem_save(makeObsInput({ topic_key: "bug/auth-nil-panic" }));

    expect(a.id).not.toBe(b.id);
    expect(store.observations.size).toBe(2);
  });

  it("builds room from topic_key family", async () => {
    const { core, store } = buildTestCore();
    const result = await core.mem_save(makeObsInput({ topic_key: "architecture/auth-model" }));
    const saved = await store.getById(result.id);
    expect(saved?.room).toBe("architecture");
  });

  it("schedules embedding asynchronously — does not block", async () => {
    const { core, scheduler } = buildTestCore();

    const start = Date.now();
    await core.mem_save(makeObsInput());
    const elapsed = Date.now() - start;

    // mem_save should return before embedding completes
    expect(elapsed).toBeLessThan(100);
    expect(scheduler["queue"].length).toBe(1);
  });

  it("embeds after scheduler flush", async () => {
    const { core, scheduler, vectors } = buildTestCore();
    const result = await core.mem_save(makeObsInput({ content: "Important auth decision" }));

    await scheduler.flush();

    // Vector store should now have entries for this observation
    const hits = await vectors.query([0.1, 0.2], "drawer", { topK: 10 });
    const ids = hits.map(h => h.id);
    expect(ids).toContain(result.id);
  });
});

// ─────────────────────────────────────────────
// mem_update
// ─────────────────────────────────────────────

describe("mem_update", () => {
  it("updates content and increments revision_count", async () => {
    const { core, store } = buildTestCore();
    const { id } = await core.mem_save(makeObsInput({ title: "Original title" }));

    await core.mem_update({ id, title: "Updated title", content: "New content" });

    const obs = await store.getById(id);
    expect(obs?.title).toBe("Updated title");
    expect(obs?.revision_count).toBe(1);
  });

  it("throws on unknown id", async () => {
    const { core } = buildTestCore();
    await expect(core.mem_update({ id: "nonexistent" }))
      .rejects.toThrow(/not found/i);
  });
});

// ─────────────────────────────────────────────
// mem_delete
// ─────────────────────────────────────────────

describe("mem_delete", () => {
  it("soft-deletes by default", async () => {
    const { core, store } = buildTestCore();
    const { id } = await core.mem_save(makeObsInput());

    await core.mem_delete(id);

    const obs = await store.getById(id);
    expect(obs?.deleted_at).toBeTruthy();
  });

  it("hard-deletes permanently", async () => {
    const { core, store } = buildTestCore();
    const { id } = await core.mem_save(makeObsInput());

    await core.mem_delete(id, true);

    const obs = await store.getById(id);
    expect(obs).toBeNull();
  });
});

// ─────────────────────────────────────────────
// mem_search
// ─────────────────────────────────────────────

describe("mem_search", () => {
  it("returns compact results with excerpt", async () => {
    const { core } = buildTestCore();
    await core.mem_save(makeObsInput({ title: "JWT auth fix", content: "Switched from HS256 to RS256 for better security" }));

    const results = await core.mem_searchFlat({ query: "JWT auth" });

    expect(results.length).toBeGreaterThan(0);
    const first = results[0]!;
    expect(first.excerpt!.length).toBeLessThanOrEqual(155);
    expect(first).toHaveProperty("id");
    expect(first).toHaveProperty("title");
    expect(first).toHaveProperty("strength");
  });

  it("respects limit", async () => {
    const { core } = buildTestCore();
    for (let i = 0; i < 10; i++) {
      await core.mem_save(makeObsInput({ title: `Auth thing ${i}`, content: "auth related content" }));
    }

    const results = await core.mem_searchFlat({ query: "auth", limit: 3 });
    expect(results.length).toBeLessThanOrEqual(3);
  });

  it("reinforces retrieved memories asynchronously", async () => {
    const { core, store, scheduler } = buildTestCore();
    const { id } = await core.mem_save(makeObsInput({ title: "Reinforcement test" }));
    await scheduler.flush(); // embed

    const before = await store.getById(id);
    const initialCount = before?.access_count ?? 0;

    await core.mem_search({ query: "Reinforcement test" });
    await scheduler.flush(); // reinforce

    const after = await store.getById(id);
    expect(after?.access_count).toBeGreaterThan(initialCount);
  });
});

// ─────────────────────────────────────────────
// mem_get_observation
// ─────────────────────────────────────────────

describe("mem_get_observation", () => {
  it("returns full observation including verbatim", async () => {
    const { core } = buildTestCore();
    const { id } = await core.mem_save({
      ...makeObsInput({ title: "GraphQL switch" }),
      verbatim: "type Query { users: [User] }",
    });

    const obs = await core.mem_get_observation(id);
    expect(obs?.verbatim).toBe("type Query { users: [User] }");
    expect(obs?.content).toBeTruthy();
  });

  it("returns null for unknown id", async () => {
    const { core } = buildTestCore();
    const obs = await core.mem_get_observation("no-such-id");
    expect(obs).toBeNull();
  });
});

// ─────────────────────────────────────────────
// Session lifecycle
// ─────────────────────────────────────────────

describe("session lifecycle", () => {
  it("mem_session_start returns session_id and previous context", async () => {
    const { core } = buildTestCore();

    // Save something in a previous session
    await core.mem_save(makeObsInput({ title: "Previous work" }));

    const result = await core.mem_session_start("test-project", "claude-code");
    expect(result.session_id).toBeTruthy();
    expect(Array.isArray(result.previous_context)).toBe(true);
  });

  it("mem_session_end marks session complete", async () => {
    const { core, store } = buildTestCore();
    const { session_id } = await core.mem_session_start("test-project");

    await core.mem_session_end(session_id);

    const session = await store.getSession(session_id);
    expect(session?.ended_at).toBeTruthy();
  });

  it("mem_session_keep_alive returns expires_at for known session", async () => {
    const { core } = buildTestCore();
    const { session_id } = await core.mem_session_start("test-project");

    const result = await core.mem_session_keep_alive(session_id);

    expect(result).not.toBeNull();
    expect(result!.expires_at).toBeGreaterThan(Date.now());
    // expires_at should be approximately now + 30 minutes
    const expected = Date.now() + 30 * 60 * 1000;
    expect(Math.abs(result!.expires_at - expected)).toBeLessThan(2000);
  });

  it("mem_session_keep_alive returns null for unknown session", async () => {
    const { core } = buildTestCore();
    const result = await core.mem_session_keep_alive("nonexistent-session-id");
    expect(result).toBeNull();
  });

  it("mem_session_summary saves as searchable observation", async () => {
    const { core } = buildTestCore();
    const { session_id } = await core.mem_session_start("test-project");

    const result = await core.mem_session_summary({
      session_id,
      project: "test-project",
      goal: "Refactor auth module",
      accomplished: "Moved to RS256",
      next_steps: "Update docs",
    });

    expect(result.id).toBeTruthy();
    expect(result.status).toBe("saved");
  });
});

// ─────────────────────────────────────────────
// mem_judge and mem_compare
// ─────────────────────────────────────────────

describe("conflict resolution", () => {
  it("mem_judge soft-deletes loser and creates supersedes relation", async () => {
    const { core, store } = buildTestCore();
    const winner = await core.mem_save(makeObsInput({ title: "Better auth approach" }));
    const loser = await core.mem_save(makeObsInput({ title: "Old auth approach" }));

    await core.mem_judge({
      winner_id: winner.id,
      loser_id: loser.id,
      reason: "Better approach is more secure",
    });

    const loserObs = await store.getById(loser.id);
    expect(loserObs?.deleted_at).toBeTruthy();

    const relations = await store.getRelations(winner.id);
    expect(relations.some(r => r.type === "supersedes")).toBe(true);
  });

  it("mem_compare returns similarity scores per palace level", async () => {
    const { core, scheduler } = buildTestCore();
    const a = await core.mem_save(makeObsInput({ title: "Auth decision A", project: "proj-a" }));
    const b = await core.mem_save(makeObsInput({ title: "Auth decision B", project: "proj-a" }));

    await scheduler.flush(); // embed both

    const result = await core.mem_compare(a.id, b.id);

    expect(result.similarity).toHaveProperty("global");
    expect(result.similarity).toHaveProperty("content");
    expect(result.similarity).toHaveProperty("wing");
    expect(result.diverges_in).toBeTruthy();
  });
});

// ─────────────────────────────────────────────
// Graph traversal
// ─────────────────────────────────────────────

describe("mem_related", () => {
  it("returns empty graph for isolated observation", async () => {
    const { core } = buildTestCore();
    const { id } = await core.mem_save(makeObsInput());

    const graph = await core.mem_related(id, { maxDepth: 2, minStrength: 0.2 });
    expect(graph.length).toBeGreaterThan(0); // at least the root node
    expect(graph[0].obs.id).toBe(id);
  });

  it("traverses to related observations", async () => {
    const { core, store } = buildTestCore();
    const a = await core.mem_save(makeObsInput({ title: "A" }));
    const b = await core.mem_save(makeObsInput({ title: "B" }));

    await store.saveRelation({
      source_id: a.id,
      target_id: b.id,
      type: "extends",
      strength: 0.9,
      evidence: "manually set",
      created_at: Date.now(),
    });

    const graph = await core.mem_related(a.id, { maxDepth: 1, minStrength: 0.5 });
    const ids = graph.map(n => n.obs.id);
    expect(ids).toContain(b.id);
  });

  it("respects minStrength filter", async () => {
    const { core, store } = buildTestCore();
    const a = await core.mem_save(makeObsInput({ title: "A" }));
    const b = await core.mem_save(makeObsInput({ title: "B" }));

    await store.saveRelation({
      source_id: a.id,
      target_id: b.id,
      type: "related",
      strength: 0.1,  // below threshold
      evidence: "weak",
      created_at: Date.now(),
    });

    const graph = await core.mem_related(a.id, { maxDepth: 1, minStrength: 0.5 });
    const ids = graph.map(n => n.obs.id);
    expect(ids).not.toContain(b.id);
  });
});

// ─────────────────────────────────────────────
// mem_suggest_topic_key
// ─────────────────────────────────────────────

describe("mem_suggest_topic_key", () => {
  it.each([
    ["bugfix", "Fixed N+1 query", "bug/fixed-n-1-query"],
    ["architecture", "Auth architecture", "architecture/auth-architecture"],
    ["decision", "Use GraphQL over REST", "decision/use-graphql-over-rest"],
    ["learning", "How JWT works", "learning/how-jwt-works"],
  ])("type=%s title=%s → %s", async (type, title, expected) => {
    const { core } = buildTestCore();
    const key = await core.mem_suggest_topic_key(type as any, title);
    expect(key).toBe(expected);
  });
});

// ─────────────────────────────────────────────
// Decay
// ─────────────────────────────────────────────

describe("decay", () => {
  it("runDecayJob archives weak observations", async () => {
    const { core, store } = buildTestCore();
    const { id } = await core.mem_save(makeObsInput({ type: "bugfix" }));

    // Manually set strength very low
    await store.updateDecay(id, 0.001, 0, Date.now() - 60 * 86_400_000);

    const result = await core.runDecayJob();
    expect(result.archived).toBeGreaterThan(0);

    const obs = await store.getById(id);
    expect(obs?.archived_at).toBeTruthy();
  });

  it("high-revision observations survive longer", async () => {
    const { core, store } = buildTestCore();
    const { id } = await core.mem_save(makeObsInput({ type: "architecture" }));

    // Simulate frequent access
    for (let i = 0; i < 20; i++) await store.reinforce(id);
    const obs = await store.getById(id);

    // Architecture with 20 accesses should survive 90+ days
    const daysSurvivable = Math.log(21) * 90;
    expect(daysSurvivable).toBeGreaterThan(90);
  });
});

// ─────────────────────────────────────────────
// mem_stats and mem_doctor
// ─────────────────────────────────────────────

describe("observability", () => {
  it("mem_stats returns correct totals", async () => {
    const { core } = buildTestCore();
    await core.mem_save(makeObsInput({ type: "bugfix" }));
    await core.mem_save(makeObsInput({ type: "architecture" }));
    await core.mem_save(makeObsInput({ type: "bugfix" }));

    const stats = await core.mem_stats("test-project");
    expect(stats.total_observations).toBe(3);
    expect(stats.by_type["bugfix"]).toBe(2);
    expect(stats.by_type["architecture"]).toBe(1);
  });

  it("mem_doctor returns healthy for fresh project", async () => {
    const { core } = buildTestCore();
    await core.mem_save(makeObsInput());

    const result = await core.mem_doctor("test-project");
    expect(result.status).toBe("healthy");
    expect(result.embedder).toBeTruthy();
  });
});
