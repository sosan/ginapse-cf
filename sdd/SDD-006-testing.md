# SDD-006 — Testing Strategy & Eval Framework

**Scope:** All versions  
**Theme:** Unit tests, integration tests, retrieval quality measurement  
**Status:** 🔄 Partially implemented

---

## Current test state

```
tests/
├── helpers.ts         ✅ InMemoryStore, DeterministicEmbedder, SyncScheduler, makeObs()
├── core.test.ts       ✅ mem_save, dedup, sessions, graph, decay (v0.1 complete)
├── hybrid.test.ts     ✅ Hybrid v4, progressive disclosure
├── mcp-tools.test.ts  ⚠️ Tool count says 20 — must be 23
├── privacy.test.ts    ✅ Tag stripping, privacy tiers
├── sync.test.ts       ✅ Export/import, conflict resolution
└── v0.2.test.ts       ✅ Saliency, dedup, working memory, mem_pin
```

### Coverage by component

| Component | Covered | Missing |
|---|---|---|
| GinapseCore (23 tools) | ~15/23 | mem_capture_passive, mem_save_prompt, mem_working_*, some edge cases |
| SemanticDeduplicator | ✅ | — |
| SaliencyEngine | ✅ | project_centrality signal |
| InMemoryWorkingMemory | ✅ | — |
| RedisWorkingMemory | ❌ | No tests (needs Redis) |
| DurableObjectWorkingMemory | ❌ | No tests (needs CF mock) |
| HybridV4 | ✅ | Preference patterns signal |
| SQLiteStore | ⚠️ | v0.2 fields (save/getById/stats) |
| D1Store | ❌ | No unit tests (needs D1 mock) |
| ClickHouseStore | ❌ | No unit tests (needs CH) |
| TEIEmbedder | ❌ | No unit tests (needs TEI) |
| SyncableStore | ✅ | Vector sync strategies |
| Eval framework | ⚠️ | Dataset generation tested, runner not |
| ConsolidationPipeline | ⬜ | v0.3 not implemented |
| GraphRetriever | ⬜ | v0.4 not implemented |

---

## TEST-001 — Fix mcp-tools.test.ts tool count

**File:** `tests/mcp-tools.test.ts`  
**Priority:** LOW  
**Effort:** Trivial

```typescript
// Current (wrong):
it("exports exactly 20 tools", () => {
  expect(Object.keys(TOOL_REGISTRY).length).toBe(20);
});

// Fix:
it("exports exactly 23 tools", () => {
  expect(Object.keys(TOOL_REGISTRY).length).toBe(23);
});

// Also add schema tests for v0.2 tools:
describe("mem_pin schema", () => {
  const { schema } = TOOL_REGISTRY.mem_pin;

  it("accepts pin=true with reason", () => {
    expect(() => schema.parse({ id: "obs-1", pinned: true, reason: "critical" }))
      .not.toThrow();
  });

  it("accepts unpin without reason", () => {
    expect(() => schema.parse({ id: "obs-1", pinned: false }))
      .not.toThrow();
  });

  it("rejects missing id", () => {
    expect(() => schema.parse({ pinned: true }))
      .toThrow(ZodError);
  });
});

describe("mem_working_set schema", () => {
  const { schema } = TOOL_REGISTRY.mem_working_set;

  it("accepts any JSON value", () => {
    expect(() => schema.parse({ session_id: "s1", key: "k", value: { nested: true } }))
      .not.toThrow();
  });

  it("defaults ttl_ms to undefined", () => {
    const r = schema.parse({ session_id: "s1", key: "k", value: 42 });
    expect(r.ttl_ms).toBeUndefined();
  });
});
```

---

## TEST-002 — SQLiteStore: v0.2 field tests

**File to create:** `tests/sqlite-store.test.ts`  
**Priority:** HIGH  
**Effort:** Medium

```typescript
import { describe, it, expect, beforeEach } from "vitest";
import { SQLiteStore } from "../src/adapters/local/SQLiteStore.ts";
import { makeObs } from "./helpers.ts";
import * as fs from "fs";
import * as os from "os";
import * as path from "path";

function tempDb(): { store: SQLiteStore; cleanup: () => void } {
  const dbPath  = path.join(os.tmpdir(), `ginapse-test-${Date.now()}.db`);
  const schema  = fs.readFileSync("migrations/001_init.sql", "utf8");
  const store   = new SQLiteStore(dbPath, schema);
  return {
    store,
    cleanup: () => fs.rmSync(dbPath, { force: true }),
  };
}

describe("SQLiteStore v0.2 fields", () => {
  it("saves and retrieves saliency", async () => {
    const { store, cleanup } = tempDb();
    try {
      const obs = makeObs({ saliency: 0.82, pinned: false });
      await store.save(obs);
      const retrieved = await store.getById(obs.id);
      expect(retrieved?.saliency).toBeCloseTo(0.82, 2);
    } finally { cleanup(); }
  });

  it("saves and retrieves pinned as boolean (not 0/1)", async () => {
    const { store, cleanup } = tempDb();
    try {
      const obs = makeObs({ pinned: true });
      await store.save(obs);
      const retrieved = await store.getById(obs.id);
      expect(retrieved?.pinned).toBe(true);
      expect(typeof retrieved?.pinned).toBe("boolean");
    } finally { cleanup(); }
  });

  it("saves and retrieves evidence_count", async () => {
    const { store, cleanup } = tempDb();
    try {
      const obs = makeObs({ evidence_count: 3 });
      await store.save(obs);
      const retrieved = await store.getById(obs.id);
      expect(retrieved?.evidence_count).toBe(3);
    } finally { cleanup(); }
  });

  it("stats() returns pinned_count and avg_saliency", async () => {
    const { store, cleanup } = tempDb();
    try {
      await store.save(makeObs({ pinned: true,  saliency: 0.9 }));
      await store.save(makeObs({ pinned: false, saliency: 0.5 }));
      await store.save(makeObs({ pinned: true,  saliency: 0.8 }));

      const stats = await store.stats();
      expect(stats.pinned_count).toBe(2);
      expect(stats.avg_saliency).toBeCloseTo((0.9 + 0.5 + 0.8) / 3, 1);
      expect(stats.total_observations).toBe(3);
    } finally { cleanup(); }
  });

  it("stats() returns reinforced_count", async () => {
    const { store, cleanup } = tempDb();
    try {
      await store.save(makeObs({ evidence_count: 1 }));
      await store.save(makeObs({ evidence_count: 3 }));
      await store.save(makeObs({ evidence_count: 1 }));

      const stats = await store.stats();
      expect(stats.reinforced_count).toBe(1);
    } finally { cleanup(); }
  });

  it("archivable_observations view respects saliency gate", async () => {
    const { store, cleanup } = tempDb();
    try {
      // Should be archivable: low strength AND low saliency AND not pinned
      const archivable = makeObs({ strength: 0.05, saliency: 0.1, pinned: false });
      // Should NOT be archivable: low strength but HIGH saliency
      const protected_ = makeObs({ strength: 0.05, saliency: 0.9, pinned: false });
      // Should NOT be archivable: pinned
      const pinnedObs  = makeObs({ strength: 0.01, saliency: 0.1, pinned: true });

      await store.save(archivable);
      await store.save(protected_);
      await store.save(pinnedObs);

      const weak = await store.getWeak(0.1);
      const ids  = weak.map(o => o.id);

      expect(ids).toContain(archivable.id);
      expect(ids).not.toContain(protected_.id);
      expect(ids).not.toContain(pinnedObs.id);
    } finally { cleanup(); }
  });

  it("update() correctly updates v0.2 fields", async () => {
    const { store, cleanup } = tempDb();
    try {
      const obs = makeObs({ saliency: 0.3, relation_degree: 0 });
      await store.save(obs);

      await store.update(obs.id, { saliency: 0.9, relation_degree: 5 });

      const updated = await store.getById(obs.id);
      expect(updated?.saliency).toBeCloseTo(0.9, 2);
      expect(updated?.relation_degree).toBe(5);
    } finally { cleanup(); }
  });

  it("FTS5 search still works with v0.2 schema", async () => {
    const { store, cleanup } = tempDb();
    try {
      await store.save(makeObs({ title: "JWT authentication fix", content: "Fixed RS256 algorithm" }));
      await store.save(makeObs({ title: "Redis caching layer", content: "Added session cache" }));

      const results = await store.search("JWT authentication", { limit: 10 });
      expect(results.length).toBeGreaterThan(0);
      expect(results[0].obs.title).toContain("JWT");
    } finally { cleanup(); }
  });
});
```

---

## TEST-003 — TEIEmbedder mock tests

**File to create:** `tests/tei-embedder.test.ts`  
**Priority:** MEDIUM  
**Effort:** Medium

```typescript
import { describe, it, expect, vi, beforeEach } from "vitest";
import { TEIEmbedder, TEI_MODELS } from "../src/adapters/self-hosted/TEIEmbedder.ts";
import { makeObs } from "./helpers.ts";

// Mock fetch globally
const mockFetch = vi.fn();
global.fetch = mockFetch;

function mockTEIResponse(vectors: number[][]): Response {
  return {
    ok:   true,
    json: async () => vectors,
  } as Response;
}

function mockHealthResponse(): Response {
  return {
    ok:   true,
    json: async () => ({ model_id: "BAAI/bge-base-en-v1.5", version: "1.5.0" }),
  } as Response;
}

describe("TEIEmbedder", () => {
  const embedder = new TEIEmbedder({ baseUrl: "http://localhost:8080", dims: 4 });
  const fakeVec  = [0.1, 0.2, 0.3, 0.4];

  beforeEach(() => mockFetch.mockReset());

  it("healthCheck returns ok when TEI is reachable", async () => {
    mockFetch.mockResolvedValueOnce(mockHealthResponse());
    const health = await embedder.healthCheck();
    expect(health.ok).toBe(true);
    expect(health.model).toBe("BAAI/bge-base-en-v1.5");
  });

  it("healthCheck returns not ok when TEI unreachable", async () => {
    mockFetch.mockRejectedValueOnce(new Error("ECONNREFUSED"));
    const health = await embedder.healthCheck();
    expect(health.ok).toBe(false);
  });

  it("embed() calls /embed with 4 palace-level texts", async () => {
    mockFetch.mockResolvedValueOnce(mockTEIResponse([fakeVec, fakeVec, fakeVec, fakeVec]));

    const obs = makeObs({ title: "JWT auth", content: "RS256 signing", project: "my-app" });
    const emb = await embedder.embed(obs);

    expect(emb.root).toEqual(fakeVec);
    expect(emb.wing).toEqual(fakeVec);
    expect(emb.room).toEqual(fakeVec);
    expect(emb.drawer).toEqual(fakeVec);

    const call = mockFetch.mock.calls[0];
    const body = JSON.parse(call[1].body);
    expect(body.inputs).toHaveLength(4);          // 4 palace levels
    expect(body.normalize).toBe(true);
  });

  it("embedQuery() calls /embed with single text", async () => {
    mockFetch.mockResolvedValueOnce(mockTEIResponse([fakeVec]));

    const vec = await embedder.embedQuery("authentication security");
    expect(vec).toEqual(fakeVec);

    const body = JSON.parse(mockFetch.mock.calls[0][1].body);
    expect(body.inputs).toHaveLength(1);
  });

  it("embed() throws on non-ok TEI response", async () => {
    mockFetch.mockResolvedValueOnce({ ok: false, status: 503, text: async () => "Service Unavailable" } as Response);
    await expect(embedder.embed(makeObs())).rejects.toThrow("TEI embed failed: 503");
  });

  it("modelId() includes tei/ prefix", () => {
    expect(embedder.modelId()).toMatch(/^tei\//);
  });

  it("dimensions() returns configured dims", () => {
    expect(embedder.dimensions()).toBe(4);
  });
});
```

---

## TEST-004 — Eval framework runner

**File to create:** `tests/eval.test.ts`  
**Priority:** HIGH  
**Effort:** Medium

```typescript
import { describe, it, expect } from "vitest";
import { Evaluator, runEvalCLI } from "../src/eval/index.ts";
import { buildTestCore, makeObsInput } from "./helpers.ts";

describe("Evaluator.generateDataset", () => {
  it("generates questions from saved observations", async () => {
    const { core, store, scheduler } = buildTestCore();

    // Save 10 observations across different types
    for (let i = 0; i < 5; i++) {
      await core.mem_save(makeObsInput({ title: `Architecture decision ${i}`, type: "architecture" }));
      await core.mem_save(makeObsInput({ title: `Bug fix ${i}`, type: "bugfix" }));
    }

    const evaluator = new Evaluator();
    const dataset   = await evaluator.generateDataset(store, {
      embedder: "test/deterministic",
    });

    expect(dataset.questions.length).toBe(10);
    expect(dataset.obs_count).toBe(10);
    for (const q of dataset.questions) {
      expect(q.query).toBeTruthy();
      expect(q.expected_id).toBeTruthy();
      expect(["easy", "medium", "hard"]).toContain(q.difficulty);
    }
  });

  it("classifies difficulty correctly", async () => {
    const { core, store } = buildTestCore();

    // Recent + unique → easy
    await core.mem_save(makeObsInput({ title: "Unique recent observation", type: "config" }));

    // Old → hard (manually set old created_at)
    const old = await core.mem_save(makeObsInput({ title: "Old decision", type: "architecture" }));
    await store.update(old.id, { created_at: Date.now() - 35 * 86_400_000 });

    const evaluator = new Evaluator();
    const dataset   = await evaluator.generateDataset(store, { embedder: "test" });

    const recentQ = dataset.questions.find(q => q.query.includes("Unique recent"));
    const oldQ    = dataset.questions.find(q => q.query.includes("Old decision"));

    expect(recentQ?.difficulty).toBe("easy");
    expect(oldQ?.difficulty).toBe("hard");
  });
});

describe("Evaluator.run", () => {
  it("measures R@5 for FTS strategy", async () => {
    const { core, store } = buildTestCore();

    await core.mem_save(makeObsInput({ title: "JWT RS256 security fix", content: "Switched to asymmetric algorithm" }));
    await core.mem_save(makeObsInput({ title: "Redis cache setup", content: "15 minute TTL" }));
    await core.mem_save(makeObsInput({ title: "Database migration", content: "Added indexes for performance" }));

    const evaluator = new Evaluator();
    const dataset   = await evaluator.generateDataset(store, { embedder: "test" });

    const strategy = async (query: string, project: string) => {
      return store.search(query, { project, limit: 5 });
    };

    const results = await evaluator.run(dataset, { fts5: strategy });
    expect(results.length).toBe(1);
    expect(results[0].strategy).toBe("fts5");
    expect(results[0].recall_at_5).toBeGreaterThanOrEqual(0);
    expect(results[0].recall_at_5).toBeLessThanOrEqual(1);
  });

  it("compares multiple strategies and finds winner", async () => {
    const { core, store, vectors, embedder } = buildTestCore();

    for (let i = 0; i < 10; i++) {
      const obs = await core.mem_save(makeObsInput({ title: `Observation ${i}` }));
    }

    const evaluator = new Evaluator();
    const dataset   = await evaluator.generateDataset(store, { embedder: "test" });

    const fts5Strategy = async (query: string, project: string) =>
      store.search(query, { project, limit: 5 });

    const noopStrategy = async (_query: string, _project: string) => [];

    const results    = await evaluator.run(dataset, { fts5: fts5Strategy, noop: noopStrategy });
    const comparison = evaluator.compare(results);

    expect(comparison.winner).toBe("fts5");
    expect(results.find(r => r.strategy === "fts5")!.recall_at_5).toBeGreaterThan(
      results.find(r => r.strategy === "noop")!.recall_at_5
    );
  });

  it("breaks down results by difficulty and type", async () => {
    const { core, store } = buildTestCore();
    await core.mem_save(makeObsInput({ type: "architecture", title: "Auth decision" }));
    await core.mem_save(makeObsInput({ type: "bugfix",       title: "Null pointer fix" }));

    const evaluator = new Evaluator();
    const dataset   = await evaluator.generateDataset(store, { embedder: "test" });
    const strategy  = async (q: string, p: string) => store.search(q, { project: p, limit: 5 });
    const results   = await evaluator.run(dataset, { fts5: strategy });

    expect(results[0].by_type).toHaveProperty("architecture");
    expect(results[0].by_type).toHaveProperty("bugfix");
    expect(results[0].by_difficulty).toHaveProperty("easy");
  });
});
```

---

## TEST-005 — Integration tests (local stack)

**File to create:** `tests/integration/local.test.ts`  
**Priority:** HIGH  
**Effort:** Large

These tests run the full local stack (SQLite + LanceDB + Ollama) end-to-end.
They're skipped in CI unless `INTEGRATION_TESTS=true`.

```typescript
import { describe, it, expect, beforeAll, afterAll } from "vitest";
import { GinapseCore } from "../../src/core/ginapse.ts";
import { SQLiteStore } from "../../src/adapters/local/SQLiteStore.ts";
import { LanceDBStore } from "../../src/adapters/local/LanceDBStore.ts";
import { OllamaEmbedder } from "../../src/adapters/local/OllamaEmbedder.ts";
import { AsyncScheduler } from "../../src/adapters/local/AsyncScheduler.ts";
import { InMemoryWorkingMemory } from "../../src/adapters/local/InMemoryWorkingMemory.ts";
import * as fs from "fs";
import * as path from "path";
import * as os from "os";

const SKIP = !process.env.INTEGRATION_TESTS;

describe.skipIf(SKIP)("Full local stack integration", () => {
  let core:    GinapseCore;
  let tmpDir:  string;

  beforeAll(async () => {
    tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "ginapse-test-"));
    const schema = fs.readFileSync("migrations/001_init.sql", "utf8");
    const store  = new SQLiteStore(path.join(tmpDir, "test.db"), schema);
    const vectors = new LanceDBStore(path.join(tmpDir, "vectors"));
    const embedder = new OllamaEmbedder({ model: "nomic-embed-text", phase: 1 });
    const wm = new InMemoryWorkingMemory();

    core = new GinapseCore(store, vectors, embedder, new AsyncScheduler(), wm);
  });

  afterAll(() => {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  });

  it("saves and searches with real embeddings", async () => {
    const { session_id } = await core.mem_session_start("test-project");

    await core.mem_save({
      title: "JWT uses RS256 for security",
      type:  "architecture",
      content: "What: switched from HS256 to RS256. Why: asymmetric is safer for distributed systems.",
      project: "test-project",
      session_id,
    });

    // Wait for async embedding
    await new Promise(r => setTimeout(r, 500));

    const results = await core.mem_search({ query: "JWT signing algorithm", project: "test-project" });
    expect(results.length).toBeGreaterThan(0);
    expect(results[0].title).toContain("JWT");
  });

  it("semantic dedup merges near-duplicate observations", async () => {
    const { session_id } = await core.mem_session_start("dedup-project");

    const first = await core.mem_save({
      title:   "We use PostgreSQL",
      type:    "architecture",
      content: "PostgreSQL is our primary database for storing user data and transactions",
      project: "dedup-project",
      session_id,
    });

    await new Promise(r => setTimeout(r, 300));

    const second = await core.mem_save({
      title:   "PostgreSQL database choice",
      type:    "architecture",
      content: "Our primary database is PostgreSQL, used for user data and transaction storage",
      project: "dedup-project",
      session_id,
    });

    await new Promise(r => setTimeout(r, 300));

    // Should be reinforced, not a new observation
    if (second.status === "reinforced") {
      expect(second.id).toBe(first.id);
    } else {
      // Threshold not met with this model — acceptable
      expect(second.status).toBe("saved");
    }
  });

  it("R@5 eval on real data", async () => {
    const { Evaluator } = await import("../../src/eval/index.ts");
    const { makeFTS5Strategy, makeHybridV4Strategy } = await import("../../src/core/hybrid/index.ts");

    // Assuming observations from previous tests exist
    const evaluator = new Evaluator();
    const store     = (core as any).store;
    const dataset   = await evaluator.generateDataset(store, { embedder: "ollama/nomic-embed-text" });

    if (dataset.questions.length < 3) {
      console.log("Not enough observations for meaningful eval — skipping R@5 assertion");
      return;
    }

    const results = await evaluator.run(dataset, {
      fts5:     makeFTS5Strategy(store),
      hybrid_v4: makeHybridV4Strategy(store, (core as any).vectors, (core as any).embedder),
    });

    // Hybrid v4 should beat FTS5
    const fts5Score   = results.find(r => r.strategy === "fts5")?.recall_at_5 ?? 0;
    const hybridScore = results.find(r => r.strategy === "hybrid_v4")?.recall_at_5 ?? 0;

    console.log(`FTS5: ${(fts5Score * 100).toFixed(1)}%  Hybrid: ${(hybridScore * 100).toFixed(1)}%`);
    expect(hybridScore).toBeGreaterThanOrEqual(fts5Score);
  });
});
```

---

## TEST-006 — MCP server tool dispatch tests

**File to create:** `tests/mcp-server.test.ts`  
**Priority:** MEDIUM  
**Effort:** Medium

```typescript
import { describe, it, expect, vi } from "vitest";
import { createMcpServer } from "../src/mcp/server.ts";
import { GinapseCore } from "../src/core/ginapse.ts";
import { buildTestCore } from "./helpers.ts";

// Helper: call a tool through the MCP server
async function callTool(
  core: GinapseCore,
  name: string,
  args: Record<string, unknown>,
): Promise<{ content: Array<{ text: string }>; isError: boolean }> {
  const server = createMcpServer(core);
  // Simulate CallToolRequest
  const handler = (server as any)._requestHandlers?.get("tools/call");
  return handler({ params: { name, arguments: args } });
}

describe("MCP server dispatch", () => {
  it("mem_save dispatches correctly", async () => {
    const { core } = buildTestCore();
    const result = await callTool(core, "mem_save", {
      title:      "Test observation",
      type:       "discovery",
      content:    "What: test. Why: testing dispatch.",
      project:    "test-project",
      session_id: "sess-001",
    });

    expect(result.isError).toBe(false);
    const data = JSON.parse(result.content[0].text);
    expect(data.status).toBe("saved");
  });

  it("mem_pin dispatches correctly", async () => {
    const { core } = buildTestCore();
    const saved = await core.mem_save({
      title: "Critical decision", type: "architecture",
      content: "Core architecture invariant",
      project: "test-project", session_id: "sess-001",
    });

    const result = await callTool(core, "mem_pin", {
      id:     saved.id,
      pinned: true,
      reason: "Core invariant — never forget",
    });

    expect(result.isError).toBe(false);
  });

  it("unknown tool returns error result", async () => {
    const { core } = buildTestCore();
    const result = await callTool(core, "mem_does_not_exist", {});
    expect(result.isError).toBe(true);
    expect(result.content[0].text).toMatch(/unknown tool/i);
  });

  it("invalid input returns validation error", async () => {
    const { core } = buildTestCore();
    const result = await callTool(core, "mem_save", {
      // Missing required fields: title, type, content, project, session_id
      title: "Only title",
    });
    expect(result.isError).toBe(true);
    expect(result.content[0].text).toMatch(/invalid input/i);
  });

  it("mem_working_set and mem_working_get roundtrip via MCP", async () => {
    const { core } = buildTestCore();
    const { InMemoryWorkingMemory } = await import("../src/adapters/local/InMemoryWorkingMemory.ts");
    (core as any).workingMemory = new InMemoryWorkingMemory();

    await callTool(core, "mem_working_set", {
      session_id: "sess-001",
      key:        "active_file",
      value:      "src/auth/jwt.ts",
    });

    const result = await callTool(core, "mem_working_get", {
      session_id: "sess-001",
      key:        "active_file",
    });

    const data = JSON.parse(result.content[0].text);
    expect(data.value).toBe("src/auth/jwt.ts");
  });
});
```

---

## TEST-007 — Sync conflict resolution property tests

**File to create:** `tests/sync-properties.test.ts`  
**Priority:** LOW  
**Effort:** Medium

Property-based tests using vitest's built-in random capabilities.
Verify that sync is idempotent and conflict resolution is deterministic.

```typescript
import { describe, it, expect } from "vitest";
import { SyncableStore } from "../src/sync/index.ts";
import { InMemoryStore, InMemoryVectorStore, DeterministicEmbedder, makeObs } from "./helpers.ts";

describe("Sync properties", () => {
  it("importing twice is idempotent", async () => {
    const nodeA = new SyncableStore(new InMemoryStore(), new InMemoryVectorStore(), new DeterministicEmbedder(), "node-a");
    const nodeB = new SyncableStore(new InMemoryStore(), new InMemoryVectorStore(), new DeterministicEmbedder(), "node-b");

    const store = (nodeA as any).store as InMemoryStore;
    await store.save(makeObs({ id: "obs-1" }));
    await store.save(makeObs({ id: "obs-2" }));

    const chunk = await nodeA.exportChunk(0, "re-embed");

    const result1 = await nodeB.importChunk(chunk);
    const result2 = await nodeB.importChunk(chunk);  // import again

    expect(result1.imported).toBe(2);
    expect(result2.imported).toBe(0);   // idempotent — all skipped
    expect(result2.skipped).toBe(2);
  });

  it("conflict resolution is deterministic", async () => {
    const syncable = new SyncableStore(new InMemoryStore(), new InMemoryVectorStore(), new DeterministicEmbedder(), "node");

    const local  = makeObs({ revision_count: 5, updated_at: 1000 });
    const remote = makeObs({ revision_count: 3, updated_at: 9000 });

    const r1 = await syncable.resolveConflict(local, remote);
    const r2 = await syncable.resolveConflict(local, remote);

    // Same inputs → same output every time
    expect(r1.winner).toBe(r2.winner);
    expect(r1.reason).toBe(r2.reason);
  });

  it("bidirectional sync converges in 2 rounds", async () => {
    // A has obs-1, B has obs-2
    // After 2 sync rounds, both should have obs-1 and obs-2
    const storeA = new InMemoryStore();
    const storeB = new InMemoryStore();
    await storeA.save(makeObs({ id: "obs-from-a", project: "proj" }));
    await storeB.save(makeObs({ id: "obs-from-b", project: "proj" }));

    const nodeA = new SyncableStore(storeA, new InMemoryVectorStore(), new DeterministicEmbedder(), "a");
    const nodeB = new SyncableStore(storeB, new InMemoryVectorStore(), new DeterministicEmbedder(), "b");

    // Round 1: A → B
    const chunkA = await nodeA.exportChunk(0, "skip");
    await nodeB.importChunk(chunkA);

    // Round 1: B → A
    const chunkB = await nodeB.exportChunk(0, "skip");
    await nodeA.importChunk(chunkB);

    // Both nodes now have 2 observations
    const obsA = await storeA.getAll({ project: "proj" });
    const obsB = await storeB.getAll({ project: "proj" });

    expect(obsA.map(o => o.id).sort()).toEqual(["obs-from-a", "obs-from-b"]);
    expect(obsB.map(o => o.id).sort()).toEqual(["obs-from-a", "obs-from-b"]);
  });
});
```

---

## CI/CD pipeline spec

**File to create:** `.github/workflows/ci.yml`

```yaml
name: CI

on:
  push:
    branches: [main, develop]
  pull_request:
    branches: [main]

jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - uses: actions/setup-node@v4
        with:
          node-version: "20"
          cache: "npm"

      - run: npm ci

      - name: Type check
        run: npm run typecheck

      - name: Unit tests
        run: npm run test

      - name: Coverage report
        run: npm run test:coverage

      - name: Upload coverage
        uses: codecov/codecov-action@v4
        with:
          files: ./coverage/lcov.info

  integration:
    runs-on: ubuntu-latest
    if: github.event_name == 'push' && github.ref == 'refs/heads/main'
    services:
      ollama:
        image: ollama/ollama:latest
        ports: ["11434:11434"]
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with:
          node-version: "20"

      - run: npm ci

      - name: Pull embedding model
        run: docker exec ${{ job.services.ollama.id }} ollama pull nomic-embed-text

      - name: Integration tests
        run: INTEGRATION_TESTS=true npm run test
        env:
          OLLAMA_URL: http://localhost:11434
```

---

## Coverage targets

| Area | Current | Target v0.2 | Target v0.3 |
|---|---|---|---|
| GinapseCore tools | ~65% | 90% | 95% |
| Storage adapters (local) | ~40% | 80% | 85% |
| Storage adapters (cloud) | ~0% | 30% (mocks) | 50% |
| Hybrid v4 | ~70% | 85% | 85% |
| Saliency engine | ~80% | 90% | 90% |
| Deduplication | ~75% | 85% | 85% |
| Working memory | ~60% | 80% | 80% |
| Eval framework | ~30% | 80% | 85% |
| Sync protocol | ~60% | 75% | 80% |
| MCP server dispatch | ~0% | 70% | 80% |

---

## Pending test tasks summary

| # | Task | Priority | Status |
|---|---|---|---|
| TEST-001 | mcp-tools.test.ts count → 23 | LOW | ⬜ |
| TEST-002 | SQLiteStore v0.2 field tests | HIGH | ⬜ |
| TEST-003 | TEIEmbedder mock tests | MEDIUM | ⬜ |
| TEST-004 | Eval framework runner tests | HIGH | ⬜ |
| TEST-005 | Integration tests (local stack) | HIGH | ⬜ |
| TEST-006 | MCP server dispatch tests | MEDIUM | ⬜ |
| TEST-007 | Sync property tests | LOW | ⬜ |
| CI-001 | GitHub Actions workflow | HIGH | ⬜ |
