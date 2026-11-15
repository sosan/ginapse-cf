# SDD-011 — Adapter Development Guide

**Scope:** All versions  
**Theme:** How to implement new IStore, IVectorStore, IEmbedder, IWorkingMemory adapters  
**Status:** ✅ Interfaces stable — ready for third-party implementations

---

## Overview

ginapse-cf uses a ports-and-adapters (hexagonal) architecture.
The core business logic (`GinapseCore`) depends only on interfaces.
Adding a new backend requires implementing one or more interfaces — no changes to core.

```
New backend (e.g. TiDB, Weaviate, Vertex AI) →
  implement IStore and/or IVectorStore →
  pass to GinapseCore →
  done
```

---

## Interface contracts

### IStore — relational storage + FTS

**File:** `src/core/interfaces.ts`

The most complex interface. 25 methods covering observations, sessions,
relations, decay, hygiene, stats, and search log.

**Minimum viable implementation (read+write):**

```typescript
// src/adapters/my-backend/MyStore.ts
import type { IStore, StoreStats, PreferencePattern } from "../../core/interfaces.ts";
import type { Observation, Session, Relation, SearchResult, SearchOpts, SaveResult, ObsType } from "../../core/types.ts";

export class MyStore implements IStore {

  // ── Required: Observations ──────────────────────────────────────

  async save(obs: Observation): Promise<SaveResult> {
    // INSERT all 32 fields from Observation into your storage
    // Key: obs.id is already generated (UUID) — don't generate a new one
    // Key: obs.pinned is boolean — coerce if your backend stores as 0/1
    throw new Error("Not implemented");
  }

  async update(id: string, patch: Partial<Observation>): Promise<void> {
    // UPDATE only the fields present in patch (partial update)
    // Always set updated_at = Date.now() if not in patch
    throw new Error("Not implemented");
  }

  async delete(id: string, hard = false): Promise<void> {
    // hard=false: set deleted_at = Date.now() (soft delete)
    // hard=true:  physically remove the row
    throw new Error("Not implemented");
  }

  async getById(id: string): Promise<Observation | null> {
    // Fetch by primary key. Return null if not found.
    // IMPORTANT: coerce storage booleans back to JS booleans
    // e.g. SQLite returns 0/1 for pinned — must return false/true
    throw new Error("Not implemented");
  }

  async getAll(opts?: { project?: string; limit?: number }): Promise<Observation[]> {
    // Filter by project if provided. Exclude deleted_at IS NOT NULL.
    // Apply limit (default 1000).
    throw new Error("Not implemented");
  }

  async search(query: string, opts: SearchOpts): Promise<SearchResult[]> {
    // Full-text keyword search.
    // Minimum: filter by query appearing in title or content.
    // Better: FTS5 (SQLite), tsvector (Postgres), tokenbf_v1 (ClickHouse).
    // Return SearchResult[] with obs, score, excerpt, sources=["fts5"]
    throw new Error("Not implemented");
  }

  // ── Required: Sessions ──────────────────────────────────────────

  async saveSession(session: Session): Promise<void> {
    throw new Error("Not implemented");
  }

  async updateSession(id: string, patch: Partial<Session>): Promise<void> {
    throw new Error("Not implemented");
  }

  async getSession(id: string): Promise<Session | null> {
    throw new Error("Not implemented");
  }

  // ── Required: Context queries ───────────────────────────────────

  async context(project: string, limit = 20): Promise<Observation[]> {
    // Recent observations for a project, ordered by created_at DESC.
    // Exclude: deleted_at IS NOT NULL, archived_at IS NOT NULL.
    throw new Error("Not implemented");
  }

  async timeline(sessionId: string): Promise<Observation[]> {
    // All observations from a session, ordered by created_at ASC.
    // Exclude: deleted_at IS NOT NULL.
    throw new Error("Not implemented");
  }

  // ── Required: Relations (graph) ─────────────────────────────────

  async saveRelation(relation: Relation): Promise<void> {
    // Upsert: (source_id, target_id, type) is the composite PK.
    // On conflict: update strength and evidence.
    throw new Error("Not implemented");
  }

  async getRelations(obsId: string): Promise<Relation[]> {
    // Return all relations where source_id = obsId OR target_id = obsId.
    // Order by strength DESC.
    throw new Error("Not implemented");
  }

  async updateRelationStrength(sourceId: string, targetId: string, strength: number): Promise<void> {
    throw new Error("Not implemented");
  }

  // ── Required: Decay ─────────────────────────────────────────────

  async updateDecay(id: string, strength: number, accessCount: number, lastAccessed: number): Promise<void> {
    throw new Error("Not implemented");
  }

  async archive(id: string): Promise<void> {
    // Set archived_at = Date.now(). Do NOT set deleted_at.
    // Archived obs are excluded from search but retrievable by ID.
    throw new Error("Not implemented");
  }

  async getWeak(threshold: number): Promise<Observation[]> {
    // Return observations that are candidates for archiving.
    // v0.2 rule: strength < threshold AND saliency < 0.3 AND pinned = false
    // v0.1 rule (acceptable fallback): strength < threshold AND pinned = false
    // Limit: 500 (avoid huge decay batches)
    throw new Error("Not implemented");
  }

  async reinforce(id: string): Promise<void> {
    // Spaced repetition: called on every search hit.
    // Must be atomic (or at least safe to call concurrently).
    // access_count++, last_accessed = Date.now(), strength = min(1.0, s + 0.05)
    throw new Error("Not implemented");
  }

  // ── Required: Hygiene ───────────────────────────────────────────

  async findByHash(hash: string, project: string, since: number): Promise<Observation | null> {
    // Rolling dedup window: find obs with same content_hash in same project
    // created after `since` timestamp (Unix ms).
    throw new Error("Not implemented");
  }

  async findByTopicKey(topicKey: string, project: string, scope: string): Promise<Observation | null> {
    // Topic key upsert: find active (not deleted) obs with same topic_key
    // in same project+scope combination.
    throw new Error("Not implemented");
  }

  // ── Required: Stats ─────────────────────────────────────────────

  async stats(project?: string): Promise<StoreStats> {
    // Aggregate statistics. All fields required:
    return {
      total_observations: 0,
      by_type:            {} as Record<ObsType, number>,
      by_project:         {},
      archived:           0,
      deleted:            0,
      avg_strength:       0,
      avg_saliency:       0,       // v0.2: average saliency score
      pinned_count:       0,       // v0.2: count of pinned observations
      reinforced_count:   0,       // v0.2: count where evidence_count > 1
      total_sessions:     0,
      total_relations:    0,
    };
  }

  // ── Required: Search log (preference patterns) ──────────────────

  async logSearch(query: string, project: string, resultTypes: ObsType[]): Promise<void> {
    // Append to search log. Used for hybrid v4 preference signal.
    // Minimum: no-op (disables preference signal but doesn't break anything)
    // Better: persist with TTL 90 days
  }

  async getPreferences(project: string, since: number): Promise<PreferencePattern[]> {
    // Return most-searched obs_types and topic_families for a project.
    // Minimum: return [] (disables preference signal)
    // Better: aggregate from search_log
    return [];
  }
}
```

### IVectorStore — semantic search

**File:** `src/core/interfaces.ts`

Simpler than IStore — 4 methods.

```typescript
// src/adapters/my-backend/MyVectorStore.ts
import type { IVectorStore, VectorQueryOpts } from "../../core/interfaces.ts";
import type { EmbeddingMap, VectorMatch } from "../../core/types.ts";

export class MyVectorStore implements IVectorStore {

  async insert(id: string, embeddings: EmbeddingMap): Promise<void> {
    // Store 4 vectors (root, wing, room, drawer) for one observation.
    // Each level is an Array<number> of length embedder.dimensions().
    // The id is the obs_id — use it as the primary key.
    // If an entry for this id+level already exists, replace it (upsert).
    throw new Error("Not implemented");
  }

  async query(
    embedding: number[],
    level: "root" | "wing" | "room" | "drawer",
    opts: VectorQueryOpts,
  ): Promise<VectorMatch[]> {
    // ANN search at a specific palace level.
    // Return top-k matches sorted by cosine similarity DESC.
    // opts.threshold: minimum similarity score (0-1) — filter below this
    // opts.topK: maximum results to return
    // opts.returnMetadata: include metadata field in results
    // Return: [{ id: obs_id, score: 0.0-1.0, metadata? }]
    throw new Error("Not implemented");
  }

  async delete(ids: string[]): Promise<void> {
    // Delete vectors for all 4 palace levels for each obs_id in ids.
    // Used by mem_delete(hard=true) and mem_judge (loser cleanup).
    throw new Error("Not implemented");
  }

  async embedderVersion(): Promise<string> {
    // Return a stable identifier for the current embedding model.
    // Used by SyncableStore to decide vector sync strategy.
    // Example: "my-vector-store/v1"
    return "my-vector-store/v1";
  }
}
```

### IEmbedder — vector generation

```typescript
// src/adapters/my-backend/MyEmbedder.ts
import type { IEmbedder, EmbedQueryOpts } from "../../core/interfaces.ts";
import type { Observation, EmbeddingMap } from "../../core/types.ts";

export class MyEmbedder implements IEmbedder {

  async embed(obs: Observation): Promise<EmbeddingMap> {
    // Generate 4 vectors from an observation.
    // Each vector must have exactly this.dimensions() elements.
    // Privacy: NEVER embed obs.prompt_context (may contain sensitive info)
    // Privacy: call stripPrivate() on content and verbatim before embedding
    //
    // Recommendation: build 4 different text prompts per palace level:
    //   root:   all fields concatenated
    //   wing:   project + type + scope + agent
    //   room:   room + topic_key + type + title
    //   drawer: content + verbatim
    throw new Error("Not implemented");
  }

  async embedQuery(text: string, opts?: EmbedQueryOpts): Promise<number[]> {
    // Generate a single vector for a search query.
    // opts.level: which palace level to target (default: "drawer")
    //   In Phase 1 (flat model): ignore level, use same model
    //   In Phase 2/3 (json2vec): use level-specific attention head
    // opts.pruned: fields to pretend are missing (json2vec zero-shot ablation)
    //   In Phase 1: ignore pruned
    throw new Error("Not implemented");
  }

  modelId(): string {
    // Stable identifier for this model.
    // Used for sync compatibility checks.
    // Convention: "provider/model-name" e.g. "openai/text-embedding-3-small"
    return "my-provider/my-model";
  }

  dimensions(): number {
    // Number of dimensions in output vectors.
    // Must match the vector store index configuration.
    // Common: 384, 768, 1024, 1536
    return 768;
  }
}
```

### IWorkingMemory — session scratchpad

```typescript
// src/adapters/my-backend/MyWorkingMemory.ts
import type { IWorkingMemory } from "../../core/working-memory.ts";
import type { AgentContext, MemSaveInput } from "../../core/types.ts";
import { DEFAULT_WORKING_MEMORY_TTL } from "../../core/working-memory.ts";

export class MyWorkingMemory implements IWorkingMemory {
  // Key-value scratchpad with TTL
  async set(sessionId: string, key: string, value: unknown, ttlMs?: number): Promise<void> { /* ... */ }
  async get(sessionId: string, key: string): Promise<unknown | null>                        { /* ... */ }
  async delete(sessionId: string, key: string): Promise<void>                               { /* ... */ }
  async keys(sessionId: string): Promise<string[]>                                          { /* ... */ }

  // Agent context (active topic, scratch, etc.)
  async setContext(sessionId: string, ctx: AgentContext): Promise<void>                     { /* ... */ }
  async getContext(sessionId: string): Promise<AgentContext | null>                         { /* ... */ }
  async updateContext(sessionId: string, patch: Partial<AgentContext>): Promise<void>       { /* ... */ }

  // Staged saves buffer
  async stageSave(sessionId: string, input: Partial<MemSaveInput>): Promise<void>           { /* ... */ }
  async getStagedSaves(sessionId: string): Promise<Partial<MemSaveInput>[]>                 { /* ... */ }
  async clearStagedSaves(sessionId: string): Promise<void>                                  { /* ... */ }

  // Lifecycle
  async flush(sessionId: string): Promise<{ context: AgentContext | null; staged_saves: Partial<MemSaveInput>[] }> { /* ... */ }
  async clear(sessionId: string): Promise<void>                                             { /* ... */ }
  ttlMs(): number { return DEFAULT_WORKING_MEMORY_TTL; }
}
```

---

## Step-by-step: adding a new IStore adapter

### Example: TiDB (MySQL-compatible distributed SQL)

**Step 1: Create the file**
```
src/adapters/self-hosted/TiDBStore.ts
```

**Step 2: Implement IStore**
```typescript
import type { IStore, StoreStats, PreferencePattern } from "../../core/interfaces.ts";
import type { Observation, Session, Relation, SearchResult, SearchOpts, SaveResult, ObsType } from "../../core/types.ts";
import { buildExcerpt } from "../../core/utils.ts";

export class TiDBStore implements IStore {
  constructor(private pool: MySQLPool) {}

  async save(obs: Observation): Promise<SaveResult> {
    await this.pool.execute(`
      INSERT INTO observations SET ?
      ON DUPLICATE KEY UPDATE updated_at = VALUES(updated_at)
    `, [{ ...obs, pinned: obs.pinned ? 1 : 0 }]);  // MySQL stores bool as tinyint
    return { id: obs.id, status: "saved" };
  }

  // ... implement all 25 methods

  private _coerce(row: any): Observation {
    // MySQL returns tinyint for boolean columns
    return { ...row, pinned: row.pinned === 1 || row.pinned === true };
  }
}
```

**Step 3: Create a migration**
```sql
-- migrations/001_init_tidb.sql
CREATE TABLE IF NOT EXISTS observations (
  id              VARCHAR(36) PRIMARY KEY,
  title           TEXT NOT NULL,
  -- ... all 32 fields, use TiDB types
  pinned          TINYINT(1) NOT NULL DEFAULT 0,  -- MySQL boolean
  FULLTEXT INDEX ft_search (title, content, verbatim)  -- TiDB FTS
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

**Step 4: Create an entrypoint**
```typescript
// src/entrypoints/tidb.ts
import { GinapseCore } from "../core/ginapse.ts";
import { TiDBStore } from "../adapters/self-hosted/TiDBStore.ts";
// ... standard pattern
```

**Step 5: Add to package.json**
```json
{
  "scripts": {
    "tidb": "tsx src/entrypoints/tidb.ts"
  },
  "optionalDependencies": {
    "mysql2": "^3.6.0"
  }
}
```

**Step 6: Add tests**
```typescript
// tests/tidb-store.test.ts
// Use docker compose to spin up TiDB for integration tests
// Skip if TIDB_URL not set
```

---

## Step-by-step: adding a new IVectorStore adapter

### Example: Weaviate (with built-in embedding)

Weaviate can optionally generate embeddings itself (via `text2vec` modules).
When using Weaviate's built-in embedding, `IEmbedder` becomes a no-op for insert.

```typescript
// src/adapters/self-hosted/WeaviateStore.ts
import type { IVectorStore, VectorQueryOpts } from "../../core/interfaces.ts";
import type { EmbeddingMap, VectorMatch } from "../../core/types.ts";

const COLLECTIONS = {
  root:   "GinapseRoot",
  wing:   "GinapseWing",
  room:   "GinapseRoom",
  drawer: "GinapseDrawer",
} as const;

export class WeaviateStore implements IVectorStore {
  constructor(private client: WeaviateClient, private useBuiltinEmbed = false) {}

  async insert(id: string, embeddings: EmbeddingMap): Promise<void> {
    await Promise.all(
      (["root", "wing", "room", "drawer"] as const).map(level =>
        this.client.data
          .creator()
          .withClassName(COLLECTIONS[level])
          .withId(this._weaviateId(id, level))
          .withProperties({ obs_id: id })
          .withVector(embeddings[level])  // supply pre-computed vector
          .do()
      )
    );
  }

  async query(embedding: number[], level: "root"|"wing"|"room"|"drawer", opts: VectorQueryOpts): Promise<VectorMatch[]> {
    const result = await this.client.graphql
      .get()
      .withClassName(COLLECTIONS[level])
      .withNearVector({ vector: embedding, certainty: opts.threshold ?? 0.0 })
      .withLimit(opts.topK)
      .withFields("obs_id _additional { certainty }")
      .do();

    return result.data.Get[COLLECTIONS[level]].map((r: any) => ({
      id:    r.obs_id,
      score: r._additional.certainty,
    }));
  }

  async delete(ids: string[]): Promise<void> {
    await Promise.all(
      (["root", "wing", "room", "drawer"] as const).flatMap(level =>
        ids.map(id =>
          this.client.data
            .deleter()
            .withClassName(COLLECTIONS[level])
            .withId(this._weaviateId(id, level))
            .do()
        )
      )
    );
  }

  async embedderVersion(): Promise<string> {
    return "weaviate/v1";
  }

  private _weaviateId(obsId: string, level: string): string {
    // Weaviate uses UUIDs — derive stable UUID from obs_id + level
    return `${obsId}-${level}`;  // simplification — use proper UUID derivation
  }
}
```

---

## Step-by-step: adding a new IEmbedder adapter

### Example: OpenAI embeddings

```typescript
// src/adapters/self-hosted/OpenAIEmbedder.ts
import type { IEmbedder, EmbedQueryOpts } from "../../core/interfaces.ts";
import type { Observation, EmbeddingMap } from "../../core/types.ts";
import { stripPrivate } from "../../core/privacy.ts";

export class OpenAIEmbedder implements IEmbedder {
  private readonly model:   string;
  private readonly _dims:   number;
  private readonly apiKey:  string;
  private readonly baseUrl: string;

  constructor(config: {
    apiKey:  string;
    model?:  string;  // default: "text-embedding-3-small"
    dims?:   number;  // default: 1536
    baseUrl?: string; // for Azure OpenAI compatibility
  }) {
    this.apiKey  = config.apiKey;
    this.model   = config.model   ?? "text-embedding-3-small";
    this._dims   = config.dims    ?? 1536;
    this.baseUrl = config.baseUrl ?? "https://api.openai.com/v1";
  }

  async embed(obs: Observation): Promise<EmbeddingMap> {
    const texts = [
      buildRootText(obs),
      buildWingText(obs),
      buildRoomText(obs),
      buildDrawerText(obs),
    ];

    // OpenAI supports batch embedding — send all 4 in one call
    const vectors = await this._batchEmbed(texts);

    return {
      root:   vectors[0],
      wing:   vectors[1],
      room:   vectors[2],
      drawer: vectors[3],
    };
  }

  async embedQuery(text: string, _opts?: EmbedQueryOpts): Promise<number[]> {
    const vectors = await this._batchEmbed([text]);
    return vectors[0];
  }

  modelId(): string { return `openai/${this.model}`; }
  dimensions(): number { return this._dims; }

  private async _batchEmbed(texts: string[]): Promise<number[][]> {
    const resp = await fetch(`${this.baseUrl}/embeddings`, {
      method: "POST",
      headers: {
        "Content-Type":  "application/json",
        "Authorization": `Bearer ${this.apiKey}`,
      },
      body: JSON.stringify({
        model: this.model,
        input: texts,
      }),
    });

    if (!resp.ok) {
      const err = await resp.text();
      throw new Error(`OpenAI embed failed: ${resp.status} ${err}`);
    }

    const data = await resp.json() as {
      data: Array<{ embedding: number[]; index: number }>;
    };

    // Sort by index to preserve order
    return data.data
      .sort((a, b) => a.index - b.index)
      .map(d => d.embedding);
  }
}

function buildRootText(obs: Observation): string {
  return [obs.title, obs.type, obs.project, obs.topic_key, obs.content, obs.verbatim ?? ""]
    .filter(Boolean).join(" | ");
}
function buildWingText(obs: Observation): string {
  return [`project:${obs.project}`, `type:${obs.type}`, `scope:${obs.scope}`].join(" ");
}
function buildRoomText(obs: Observation): string {
  return [obs.room ? `room:${obs.room}` : "", obs.topic_key ?? "", obs.type, obs.title]
    .filter(Boolean).join(" ");
}
function buildDrawerText(obs: Observation): string {
  return [
    stripPrivate(obs.content),
    obs.verbatim ? stripPrivate(obs.verbatim) : "",
  ].filter(Boolean).join("\n\n");
}
```

---

## Common implementation pitfalls

### Pitfall 1: Not coercing booleans

SQLite, ClickHouse, MySQL store booleans as 0/1.
Always coerce back to `true`/`false` in `getById()` and `getAll()`:

```typescript
// ❌ Wrong:
return row as Observation;  // pinned might be 0 or 1

// ✅ Correct:
return { ...row, pinned: row.pinned === 1 || row.pinned === true };
```

### Pitfall 2: Forgetting FINAL in ClickHouse

ClickHouse `ReplacingMergeTree` keeps old versions until background merge.
Always use `FINAL` to get the latest version:

```sql
-- ❌ Wrong: may return stale rows
SELECT * FROM observations WHERE id = ?

-- ✅ Correct:
SELECT * FROM observations FINAL WHERE id = ?
```

### Pitfall 3: Blocking reinforce()

`reinforce()` is called on every search hit (async scheduler).
Must be fast and non-blocking:

```typescript
// ❌ Wrong: SELECT then UPDATE (two round-trips)
async reinforce(id: string): Promise<void> {
  const obs = await this.getById(id);
  await this.update(id, { access_count: obs.access_count + 1 });
}

// ✅ Correct: single atomic UPDATE
async reinforce(id: string): Promise<void> {
  await this.db.execute(`
    UPDATE observations
    SET access_count  = access_count + 1,
        last_accessed = ?,
        strength      = MIN(1.0, strength + 0.05),
        updated_at    = ?
    WHERE id = ?
  `, [Date.now(), Date.now(), id]);
}
```

### Pitfall 4: Not handling null archived_at vs 0

ClickHouse uses 0 for "not archived" (no NULL in UInt64).
SQLite/Postgres use NULL.
Always normalize in `_rowToObs()`:

```typescript
// Handles both backends:
archived_at: row.archived_at === 0 || row.archived_at === null
  ? null
  : row.archived_at as number,
```

### Pitfall 5: Wrong getWeak() query

In v0.2 archiving requires BOTH low decay AND low saliency.
Wrong implementation archives high-saliency memories:

```typescript
// ❌ Wrong (v0.1 logic):
async getWeak(threshold: number): Promise<Observation[]> {
  return this.db.all("SELECT * FROM obs WHERE strength < ? AND deleted_at IS NULL", [threshold]);
}

// ✅ Correct (v0.2 logic):
async getWeak(threshold: number): Promise<Observation[]> {
  return this.db.all(`
    SELECT * FROM observations
    WHERE strength < ?
      AND saliency < 0.3
      AND pinned = 0
      AND deleted_at IS NULL
      AND archived_at IS NULL
    LIMIT 500
  `, [threshold]);
}
```

### Pitfall 6: Forgetting to strip private tags before embedding

The IEmbedder receives the full observation — must strip private tags:

```typescript
// ❌ Wrong: embeds private content
async embed(obs: Observation): Promise<EmbeddingMap> {
  return this._callModel(obs.content);
}

// ✅ Correct:
async embed(obs: Observation): Promise<EmbeddingMap> {
  const safeContent  = stripPrivate(obs.content);
  const safeVerbatim = obs.verbatim ? stripPrivate(obs.verbatim) : "";
  // NEVER embed prompt_context
  return this._callModel(safeContent, safeVerbatim);
}
```

---

## Testing your adapter

### Minimal test checklist

```typescript
describe("MyStore (adapter contract)", () => {
  let store: MyStore;

  beforeEach(() => { store = new MyStore(/* test connection */); });
  afterEach(() => { /* cleanup */ });

  // Observations
  it("saves and retrieves by id", async () => { /* */ });
  it("coerces pinned to boolean (not 0/1)", async () => { /* */ });
  it("soft delete sets deleted_at", async () => { /* */ });
  it("hard delete removes row", async () => { /* */ });
  it("update() applies partial patch", async () => { /* */ });

  // Dedup
  it("findByHash returns match within window", async () => { /* */ });
  it("findByTopicKey returns active obs", async () => { /* */ });

  // Decay
  it("reinforce() increments access_count atomically", async () => { /* */ });
  it("getWeak() respects saliency gate (v0.2)", async () => { /* */ });
  it("archive() sets archived_at not deleted_at", async () => { /* */ });

  // Search
  it("search() returns results for keyword match", async () => { /* */ });
  it("search() excludes deleted and archived obs", async () => { /* */ });

  // Stats (v0.2)
  it("stats() returns pinned_count", async () => { /* */ });
  it("stats() returns avg_saliency", async () => { /* */ });
  it("stats() returns reinforced_count", async () => { /* */ });

  // Context
  it("context() returns recent obs for project", async () => { /* */ });
  it("timeline() returns session obs in order", async () => { /* */ });

  // Relations
  it("saveRelation() upserts on conflict", async () => { /* */ });
  it("getRelations() returns both source and target", async () => { /* */ });
});
```

### Use helpers.ts InMemoryStore as reference

`tests/helpers.ts` contains `InMemoryStore` — the canonical reference implementation.
Your adapter should behave identically to `InMemoryStore` for all test inputs.

---

## Adapter registry (current + planned)

| Adapter | Interface | Status | Notes |
|---|---|---|---|
| SQLiteStore | IStore | ✅ v0.2 | Primary local store |
| D1Store | IStore | ✅ v0.2 | Cloudflare D1 |
| PostgresStore | IStore | ⚠️ v0.2 partial | Missing v0.2 fields |
| ClickHouseStore | IStore + IVectorStore | ✅ v0.2 | Unified store |
| LanceDBStore | IVectorStore | ✅ | Local vector store |
| VectorizeStore | IVectorStore | ✅ | Cloudflare Vectorize |
| QdrantStore | IVectorStore | ✅ | Self-hosted vectors |
| OllamaEmbedder | IEmbedder | ✅ | Phase 1 local |
| TEIEmbedder | IEmbedder | ✅ | Production embedder |
| WorkersAIEmbedder | IEmbedder | ✅ | Cloudflare AI |
| InMemoryWorkingMemory | IWorkingMemory | ✅ v0.2 | Local/test |
| RedisWorkingMemory | IWorkingMemory | ✅ v0.2 | Self-hosted |
| DurableObjectWorkingMemory | IWorkingMemory | ✅ v0.2 | Cloudflare |
| **Planned** | | | |
| OpenAIEmbedder | IEmbedder | ⬜ | Cloud embeddings |
| CohereEmbedder | IEmbedder | ⬜ | Multilingual |
| WeaviateStore | IVectorStore | ⬜ | With built-in embed |
| pgvectorStore | IVectorStore | ⬜ | Postgres native |
| TiDBStore | IStore | ⬜ | Distributed MySQL |
| SurrealDBStore | IStore + IVectorStore | ⬜ | Multi-model DB |

---

## Pending adapter tasks

| # | Task | Priority | Done |
|---|---|---|---|
| ADP-001 | PostgresStore: complete v0.2 fields (see SDD-001 TASK-001) | 🔴 HIGH | ⬜ |
| ADP-002 | OpenAIEmbedder adapter | 🟡 MEDIUM | ⬜ |
| ADP-003 | CohereEmbedder adapter (multilingual) | 🟡 MEDIUM | ⬜ |
| ADP-004 | pgvectorStore adapter | 🟢 LOW | ⬜ |
| ADP-005 | WeaviateStore adapter | 🟢 LOW | ⬜ |
| ADP-006 | Adapter contract test suite (shared test helpers) | 🟠 HIGH | ⬜ |
| ADP-007 | TiDBStore: complete integration tests | 🟢 LOW | ⬜ |
| ADP-008 | CohereEmbedder adapter | 🟡 MEDIUM | ⬜ |
| ADP-009 | FallbackEmbedder (no-op, enables zero-embedder mode) | 🟠 MEDIUM | ⬜ |

---

## IScheduler interface spec

**File:** `src/core/interfaces.ts`

Controls when async work (embedding, relation detection, saliency refresh)
is executed. Two adapters: local (immediate async) and CF Workers (waitUntil).

```typescript
interface IScheduler {
  // Schedule a fire-and-forget async task.
  // The task MUST NOT throw — errors are caught internally.
  // The caller returns immediately; the task runs in the background.
  schedule(fn: () => Promise<void>): void;
}
```

### AsyncScheduler (local)

```typescript
// src/adapters/local/AsyncScheduler.ts
export class AsyncScheduler implements IScheduler {
  schedule(fn: () => Promise<void>): void {
    // Fire and forget — errors logged, never propagate to caller
    fn().catch(err => console.error("[scheduler] async task failed:", err));
  }
}
```

### WaitUntilScheduler (Cloudflare Workers)

```typescript
// src/adapters/cloudflare/WaitUntilScheduler.ts
export class WaitUntilScheduler implements IScheduler {
  constructor(private ctx: ExecutionContext) {}

  schedule(fn: () => Promise<void>): void {
    // waitUntil keeps the Worker alive until the task completes
    // Without this, CF would kill the process before embedding finishes
    this.ctx.waitUntil(
      fn().catch(err => console.error("[scheduler] waitUntil task failed:", err))
    );
  }
}
```

### BatchScheduler (high-throughput local)

For local deployments with many concurrent saves. Runs up to N tasks in parallel.

```typescript
// src/adapters/local/BatchScheduler.ts
export class BatchScheduler implements IScheduler {
  private queue:   Array<() => Promise<void>> = [];
  private running: number = 0;

  constructor(private maxConcurrent = 3) {}

  schedule(fn: () => Promise<void>): void {
    this.queue.push(fn);
    this._drain();
  }

  private async _drain(): Promise<void> {
    while (this.running < this.maxConcurrent && this.queue.length > 0) {
      const fn = this.queue.shift()!;
      this.running++;
      fn()
        .catch(err => console.error("[batch-scheduler] task failed:", err))
        .finally(() => { this.running--; this._drain(); });
    }
  }
}
```

**When to use BatchScheduler:**
```typescript
// Single agent:     AsyncScheduler (default)
// 3-10 agents:      BatchScheduler(3)
// 10+ agents:       BatchScheduler(5) + Redis working memory
const scheduler = process.env.BATCH_EMBED === "true"
  ? new BatchScheduler(parseInt(process.env.BATCH_SIZE ?? "3"))
  : new AsyncScheduler();
```

---

## ISyncable interface spec

**File:** `src/core/interfaces.ts`

Implemented by `SyncableStore` — wraps any IStore + IVectorStore pair
and adds export/import capabilities for bidirectional sync.

```typescript
interface ISyncable {
  // Export observations modified since a timestamp
  exportChunk(since: number, strategy: VectorSyncStrategy): Promise<SyncChunk>;

  // Import a chunk received from a remote node
  importChunk(chunk: SyncChunk): Promise<SyncResult>;

  // Current sync manifest (node_id, last_sync_at, checksum)
  manifest(): Promise<SyncManifest>;

  // Resolve conflict between local and remote versions of same obs
  resolveConflict(local: Observation, remote: Observation): Promise<ConflictResolution>;
}
```

**SyncableStore** wraps existing adapters — you don't implement ISyncable directly:

```typescript
// Usage: wrap any IStore + IVectorStore
const syncable = new SyncableStore(
  store,      // any IStore implementation
  vectors,    // any IVectorStore implementation
  embedder,   // any IEmbedder (for re-embed strategy)
  "node-001", // stable node identifier
);

// Now syncable has all IStore + ISyncable methods
const chunk = await syncable.exportChunk(lastSyncAt, "re-embed");
```

---

## Step-by-step: adding a new IWorkingMemory adapter

### Example: Upstash Redis (serverless Redis for edge functions)

Upstash provides an HTTP-based Redis compatible with Cloudflare Workers
(no TCP connections — uses REST API).

```typescript
// src/adapters/cloudflare/UpstashWorkingMemory.ts
import type { IWorkingMemory } from "../../core/working-memory.ts";
import type { AgentContext, MemSaveInput } from "../../core/types.ts";
import { DEFAULT_WORKING_MEMORY_TTL } from "../../core/working-memory.ts";

export interface UpstashConfig {
  url:   string;  // https://YOUR-ENDPOINT.upstash.io
  token: string;  // UPSTASH_REDIS_REST_TOKEN
}

export class UpstashWorkingMemory implements IWorkingMemory {
  private readonly prefix = "ginapse:wm:";
  private readonly _ttlMs: number;

  constructor(private config: UpstashConfig, ttlMs = DEFAULT_WORKING_MEMORY_TTL) {
    this._ttlMs = ttlMs;
  }

  ttlMs(): number { return this._ttlMs; }

  // ── HTTP helper ─────────────────────────────────────────────────

  private async _cmd(...args: unknown[]): Promise<unknown> {
    const resp = await fetch(this.config.url, {
      method: "POST",
      headers: {
        "Authorization": `Bearer ${this.config.token}`,
        "Content-Type":  "application/json",
      },
      body: JSON.stringify(args),
    });
    if (!resp.ok) throw new Error(`Upstash error: ${resp.status}`);
    const data = await resp.json() as { result: unknown; error?: string };
    if (data.error) throw new Error(`Upstash: ${data.error}`);
    return data.result;
  }

  // ── IWorkingMemory implementation ───────────────────────────────

  async set(sessionId: string, key: string, value: unknown, ttlMs?: number): Promise<void> {
    const ttlSec = Math.ceil((ttlMs ?? this._ttlMs) / 1000);
    await this._cmd("SET", `${this.prefix}${sessionId}:kv:${key}`,
      JSON.stringify(value), "EX", ttlSec);
  }

  async get(sessionId: string, key: string): Promise<unknown | null> {
    const raw = await this._cmd("GET", `${this.prefix}${sessionId}:kv:${key}`);
    return raw ? JSON.parse(raw as string) : null;
  }

  async delete(sessionId: string, key: string): Promise<void> {
    await this._cmd("DEL", `${this.prefix}${sessionId}:kv:${key}`);
  }

  async keys(sessionId: string): Promise<string[]> {
    const pattern = `${this.prefix}${sessionId}:kv:*`;
    const result  = await this._cmd("KEYS", pattern) as string[];
    const prefix  = `${this.prefix}${sessionId}:kv:`;
    return result.map(k => k.replace(prefix, ""));
  }

  async setContext(sessionId: string, ctx: AgentContext): Promise<void> {
    const ttlSec = Math.ceil(this._ttlMs * 2 / 1000);
    await this._cmd("SET", `${this.prefix}${sessionId}:ctx`,
      JSON.stringify(ctx), "EX", ttlSec);
  }

  async getContext(sessionId: string): Promise<AgentContext | null> {
    const raw = await this._cmd("GET", `${this.prefix}${sessionId}:ctx`);
    return raw ? JSON.parse(raw as string) : null;
  }

  async updateContext(sessionId: string, patch: Partial<AgentContext>): Promise<void> {
    const existing = await this.getContext(sessionId);
    if (existing) {
      await this.setContext(sessionId, { ...existing, ...patch, last_active: Date.now() });
    }
  }

  async stageSave(sessionId: string, input: Partial<MemSaveInput>): Promise<void> {
    const existing = await this.getStagedSaves(sessionId);
    existing.push(input);
    const ttlSec = Math.ceil(this._ttlMs * 4 / 1000);
    await this._cmd("SET", `${this.prefix}${sessionId}:staging`,
      JSON.stringify(existing), "EX", ttlSec);
  }

  async getStagedSaves(sessionId: string): Promise<Partial<MemSaveInput>[]> {
    const raw = await this._cmd("GET", `${this.prefix}${sessionId}:staging`);
    return raw ? JSON.parse(raw as string) : [];
  }

  async clearStagedSaves(sessionId: string): Promise<void> {
    await this._cmd("DEL", `${this.prefix}${sessionId}:staging`);
  }

  async flush(sessionId: string): Promise<{
    context: AgentContext | null;
    staged_saves: Partial<MemSaveInput>[];
  }> {
    const [context, staged_saves] = await Promise.all([
      this.getContext(sessionId),
      this.getStagedSaves(sessionId),
    ]);
    await this.clear(sessionId);
    return { context, staged_saves };
  }

  async clear(sessionId: string): Promise<void> {
    const keys = await this._cmd("KEYS", `${this.prefix}${sessionId}:*`) as string[];
    if (keys.length > 0) {
      await this._cmd("DEL", ...keys);
    }
  }
}
```

**Usage in worker.ts (Cloudflare):**
```typescript
import { UpstashWorkingMemory } from "../adapters/cloudflare/UpstashWorkingMemory.ts";

const wm = new UpstashWorkingMemory({
  url:   env.UPSTASH_REDIS_REST_URL,
  token: env.UPSTASH_REDIS_REST_TOKEN,
});
// No connect() needed — HTTP-based
const core = new GinapseCore(store, vectors, embedder, scheduler, wm);
```

---

## Step-by-step: adding a new IScheduler adapter

### Example: Queue-based scheduler (for rate limiting)

When embedding throughput must be limited (e.g. OpenAI API rate limits):

```typescript
// src/adapters/self-hosted/RateLimitedScheduler.ts
export class RateLimitedScheduler implements IScheduler {
  private queue:          Array<() => Promise<void>> = [];
  private tokensPerSec:   number;
  private lastRefill:     number = Date.now();
  private tokens:         number;

  constructor(requestsPerSecond = 10) {
    this.tokensPerSec = requestsPerSecond;
    this.tokens       = requestsPerSecond;
    setInterval(() => this._refill(), 100);  // refill every 100ms
  }

  schedule(fn: () => Promise<void>): void {
    this.queue.push(fn);
    this._drain();
  }

  private _refill(): void {
    const now     = Date.now();
    const elapsed = (now - this.lastRefill) / 1000;
    this.tokens   = Math.min(this.tokensPerSec, this.tokens + elapsed * this.tokensPerSec);
    this.lastRefill = now;
    if (this.queue.length > 0) this._drain();
  }

  private _drain(): void {
    while (this.tokens >= 1 && this.queue.length > 0) {
      this.tokens -= 1;
      const fn = this.queue.shift()!;
      fn().catch(err => console.error("[rate-limited-scheduler]", err));
    }
  }
}
```

**Usage when using OpenAI embedder (rate limits apply):**
```typescript
const scheduler = new RateLimitedScheduler(
  parseInt(process.env.EMBED_RPS ?? "5")  // 5 embed requests/second
);
const core = new GinapseCore(store, vectors, embedder, scheduler);
```

---

## Shared adapter contract test helpers (ADP-006 spec)

The goal is a single test utility that any adapter can import to run the
full contract compliance suite without duplicating test code.

### File: `tests/adapter-contract.ts`

```typescript
// tests/adapter-contract.ts
// Usage:
//   import { runIStoreContract } from "./adapter-contract.ts";
//   describe("MyStore contract", () => runIStoreContract(() => new MyStore(...)));

import { describe, it, expect, beforeEach, afterEach } from "vitest";
import type { IStore } from "../src/core/interfaces.ts";
import { makeObs } from "./helpers.ts";

export function runIStoreContract(
  factory:  () => IStore,
  cleanup?: (store: IStore) => Promise<void>,
) {
  let store: IStore;

  beforeEach(() => { store = factory(); });
  afterEach(async () => { if (cleanup) await cleanup(store); });

  // ── Observation CRUD ─────────────────────────────────────────

  it("[contract] save() and getById() roundtrip", async () => {
    const obs = makeObs({ title: "Contract test" });
    await store.save(obs);
    const retrieved = await store.getById(obs.id);
    expect(retrieved).not.toBeNull();
    expect(retrieved!.title).toBe("Contract test");
  });

  it("[contract] getById() returns null for unknown id", async () => {
    expect(await store.getById("nonexistent-id")).toBeNull();
  });

  it("[contract] pinned coerced to boolean (not 0 or 1)", async () => {
    const obs = makeObs({ pinned: true });
    await store.save(obs);
    const retrieved = await store.getById(obs.id);
    expect(typeof retrieved!.pinned).toBe("boolean");
    expect(retrieved!.pinned).toBe(true);
  });

  it("[contract] update() applies partial patch only", async () => {
    const obs = makeObs({ title: "Original", saliency: 0.5 });
    await store.save(obs);
    await store.update(obs.id, { title: "Updated" });
    const updated = await store.getById(obs.id);
    expect(updated!.title).toBe("Updated");
    expect(updated!.saliency).toBeCloseTo(0.5);  // unchanged
  });

  it("[contract] soft delete sets deleted_at, not removes row", async () => {
    const obs = makeObs();
    await store.save(obs);
    await store.delete(obs.id, false);
    const deleted = await store.getById(obs.id);
    expect(deleted!.deleted_at).not.toBeNull();
  });

  it("[contract] hard delete removes row completely", async () => {
    const obs = makeObs();
    await store.save(obs);
    await store.delete(obs.id, true);
    expect(await store.getById(obs.id)).toBeNull();
  });

  it("[contract] getAll() excludes soft-deleted", async () => {
    const obs = makeObs({ project: "contract-project" });
    await store.save(obs);
    await store.delete(obs.id, false);
    const all = await store.getAll({ project: "contract-project" });
    expect(all.find(o => o.id === obs.id)).toBeUndefined();
  });

  // ── Deduplication ─────────────────────────────────────────────

  it("[contract] findByHash() returns match within time window", async () => {
    const obs = makeObs({ content_hash: "hash-abc", project: "p1" });
    await store.save(obs);
    const found = await store.findByHash("hash-abc", "p1", Date.now() - 1000);
    expect(found).not.toBeNull();
    expect(found!.id).toBe(obs.id);
  });

  it("[contract] findByHash() returns null outside time window", async () => {
    const obs = makeObs({ content_hash: "hash-old", project: "p1" });
    await store.save(obs);
    const found = await store.findByHash("hash-old", "p1", Date.now() + 1000);
    expect(found).toBeNull();
  });

  it("[contract] findByTopicKey() returns active obs", async () => {
    const obs = makeObs({ topic_key: "architecture/test-key", project: "p1", scope: "project" });
    await store.save(obs);
    const found = await store.findByTopicKey("architecture/test-key", "p1", "project");
    expect(found).not.toBeNull();
  });

  it("[contract] findByTopicKey() excludes deleted obs", async () => {
    const obs = makeObs({ topic_key: "decision/deleted", project: "p1", scope: "project" });
    await store.save(obs);
    await store.delete(obs.id, true);
    const found = await store.findByTopicKey("decision/deleted", "p1", "project");
    expect(found).toBeNull();
  });

  // ── Decay ──────────────────────────────────────────────────────

  it("[contract] reinforce() increments access_count", async () => {
    const obs = makeObs({ access_count: 0 });
    await store.save(obs);
    await store.reinforce(obs.id);
    const updated = await store.getById(obs.id);
    expect(updated!.access_count).toBe(1);
  });

  it("[contract] reinforce() caps strength at 1.0", async () => {
    const obs = makeObs({ strength: 0.99 });
    await store.save(obs);
    await store.reinforce(obs.id);
    const updated = await store.getById(obs.id);
    expect(updated!.strength).toBeLessThanOrEqual(1.0);
  });

  it("[contract] archive() sets archived_at but NOT deleted_at", async () => {
    const obs = makeObs();
    await store.save(obs);
    await store.archive(obs.id);
    const archived = await store.getById(obs.id);
    expect(archived!.archived_at).not.toBeNull();
    expect(archived!.deleted_at).toBeNull();
  });

  it("[contract] getWeak() excludes pinned observations (v0.2)", async () => {
    const pinned = makeObs({ strength: 0.01, saliency: 0.05, pinned: true });
    await store.save(pinned);
    const weak = await store.getWeak(0.1);
    expect(weak.find(o => o.id === pinned.id)).toBeUndefined();
  });

  it("[contract] getWeak() excludes high-saliency observations (v0.2)", async () => {
    const salient = makeObs({ strength: 0.01, saliency: 0.8, pinned: false });
    await store.save(salient);
    const weak = await store.getWeak(0.1);
    expect(weak.find(o => o.id === salient.id)).toBeUndefined();
  });

  // ── Stats (v0.2) ───────────────────────────────────────────────

  it("[contract] stats() returns pinned_count", async () => {
    await store.save(makeObs({ pinned: true }));
    await store.save(makeObs({ pinned: false }));
    const stats = await store.stats();
    expect(stats.pinned_count).toBeGreaterThanOrEqual(1);
  });

  it("[contract] stats() returns avg_saliency", async () => {
    await store.save(makeObs({ saliency: 0.8 }));
    const stats = await store.stats();
    expect(stats.avg_saliency).toBeGreaterThan(0);
    expect(stats.avg_saliency).toBeLessThanOrEqual(1);
  });

  it("[contract] stats() returns reinforced_count (evidence_count > 1)", async () => {
    await store.save(makeObs({ evidence_count: 3 }));
    await store.save(makeObs({ evidence_count: 1 }));
    const stats = await store.stats();
    expect(stats.reinforced_count).toBeGreaterThanOrEqual(1);
  });

  it("[contract] stats() excludes deleted from counts", async () => {
    const obs = makeObs();
    await store.save(obs);
    const before = await store.stats();
    await store.delete(obs.id, true);
    const after = await store.stats();
    expect(after.total_observations).toBeLessThan(before.total_observations);
  });

  // ── Search ─────────────────────────────────────────────────────

  it("[contract] search() returns results for keyword match", async () => {
    await store.save(makeObs({ title: "Unique-xyzabc keyword test" }));
    const results = await store.search("Unique-xyzabc", { limit: 5 });
    expect(results.length).toBeGreaterThan(0);
  });

  it("[contract] search() excludes deleted observations", async () => {
    const obs = makeObs({ title: "Deletable-obs keyword" });
    await store.save(obs);
    await store.delete(obs.id, true);
    const results = await store.search("Deletable-obs", { limit: 5 });
    expect(results.find(r => r.obs.id === obs.id)).toBeUndefined();
  });

  // ── Context ────────────────────────────────────────────────────

  it("[contract] context() returns recent obs sorted DESC", async () => {
    const older = makeObs({ project: "ctx-test", created_at: Date.now() - 5000 });
    const newer = makeObs({ project: "ctx-test", created_at: Date.now() });
    await store.save(older);
    await store.save(newer);
    const ctx = await store.context("ctx-test", 10);
    expect(ctx[0].created_at).toBeGreaterThanOrEqual(ctx[1].created_at);
  });

  it("[contract] timeline() returns session obs sorted ASC", async () => {
    const session = "timeline-session-" + Date.now();
    const first  = makeObs({ session_id: session, created_at: Date.now() - 3000 });
    const second = makeObs({ session_id: session, created_at: Date.now() });
    await store.save(first);
    await store.save(second);
    const tl = await store.timeline(session);
    expect(tl.length).toBe(2);
    expect(tl[0].created_at).toBeLessThanOrEqual(tl[1].created_at);
  });

  // ── Relations ──────────────────────────────────────────────────

  it("[contract] saveRelation() and getRelations() roundtrip", async () => {
    const [a, b] = [makeObs(), makeObs()];
    await store.save(a);
    await store.save(b);
    await store.saveRelation({
      source_id: a.id, target_id: b.id,
      type: "related", strength: 0.9,
      evidence: "test", created_at: Date.now(),
    });
    const rels = await store.getRelations(a.id);
    expect(rels.length).toBeGreaterThan(0);
    expect(rels[0].target_id).toBe(b.id);
  });

  it("[contract] getRelations() returns both source and target edges", async () => {
    const [a, b] = [makeObs(), makeObs()];
    await store.save(a);
    await store.save(b);
    await store.saveRelation({
      source_id: a.id, target_id: b.id,
      type: "extends", strength: 0.7,
      evidence: "", created_at: Date.now(),
    });
    // Query from target side
    const rels = await store.getRelations(b.id);
    expect(rels.find(r => r.source_id === a.id)).toBeDefined();
  });
}
```

### Usage in adapter tests

```typescript
// tests/tidb-store.test.ts
import { describe } from "vitest";
import { runIStoreContract } from "./adapter-contract.ts";
import { TiDBStore } from "../src/adapters/self-hosted/TiDBStore.ts";

const SKIP = !process.env.TIDB_URL;

describe.skipIf(SKIP)("TiDBStore contract", () =>
  runIStoreContract(
    () => new TiDBStore(process.env.TIDB_URL!),
    async (store) => { /* cleanup: drop test rows */ },
  )
);

// tests/postgres-store.test.ts
import { runIStoreContract } from "./adapter-contract.ts";
import { PostgresStore } from "../src/adapters/self-hosted/PostgresStore.ts";

describe.skipIf(!process.env.DATABASE_URL)("PostgresStore contract", () =>
  runIStoreContract(
    () => new PostgresStore(process.env.DATABASE_URL!),
  )
);
```

---

## Additional pitfalls

### Pitfall 7: Missing `ping()` for health endpoint

The health endpoint calls `store.ping()` — adapters must implement it:

```typescript
// ❌ Missing: health endpoint throws
class MyStore implements IStore {
  // ping() not implemented → health check fails
}

// ✅ Add ping():
async ping(): Promise<{ ok: boolean; latency_ms: number }> {
  const t0 = Date.now();
  try {
    // Use cheapest possible query
    await this.db.prepare("SELECT 1").get();
    return { ok: true, latency_ms: Date.now() - t0 };
  } catch {
    return { ok: false, latency_ms: Date.now() - t0 };
  }
}
```

### Pitfall 8: `update()` not updating `updated_at`

```typescript
// ❌ Wrong: updated_at stays stale
async update(id: string, patch: Partial<Observation>): Promise<void> {
  const sets = Object.keys(patch).map(k => `${k} = ?`).join(", ");
  await this.db.run(`UPDATE observations SET ${sets} WHERE id = ?`,
    [...Object.values(patch), id]);
}

// ✅ Correct: always update updated_at
async update(id: string, patch: Partial<Observation>): Promise<void> {
  const withTimestamp = { ...patch, updated_at: Date.now() };
  const sets   = Object.keys(withTimestamp).map(k => `${k} = ?`).join(", ");
  await this.db.prepare(`UPDATE observations SET ${sets} WHERE id = ?`)
    .run([...Object.values(withTimestamp), id]);
}
```

### Pitfall 9: `search()` including archived observations

```typescript
// ❌ Wrong: archived obs appear in search results
async search(query: string, opts: SearchOpts): Promise<SearchResult[]> {
  return this.db.all(
    "SELECT * FROM observations WHERE content LIKE ? AND deleted_at IS NULL",
    [`%${query}%`]
  );
}

// ✅ Correct: exclude both deleted AND archived
async search(query: string, opts: SearchOpts): Promise<SearchResult[]> {
  const { includeArchived = false } = opts;
  const archiveClause = includeArchived ? "" : "AND archived_at IS NULL";
  return this.db.all(
    `SELECT * FROM observations
     WHERE content LIKE ? AND deleted_at IS NULL ${archiveClause}
     LIMIT ?`,
    [`%${query}%`, opts.limit ?? 10]
  );
}
```

### Pitfall 10: `saveRelation()` not upserting

Relations have a composite PK `(source_id, target_id, type)`.
Saving the same relation twice should update strength, not create a duplicate:

```typescript
// ❌ Wrong: fails or creates duplicates on second call
async saveRelation(rel: Relation): Promise<void> {
  await this.db.run("INSERT INTO relations VALUES (?, ?, ?, ?, ?, ?)", [...]);
}

// ✅ Correct: upsert on conflict
async saveRelation(rel: Relation): Promise<void> {
  await this.db.prepare(`
    INSERT INTO relations (source_id, target_id, type, strength, evidence, created_at)
    VALUES (?, ?, ?, ?, ?, ?)
    ON CONFLICT (source_id, target_id, type)
    DO UPDATE SET strength = excluded.strength,
                  evidence = excluded.evidence,
                  created_at = excluded.created_at
  `).run(rel.source_id, rel.target_id, rel.type, rel.strength, rel.evidence, rel.created_at);
}
```

---

## CohereEmbedder spec (planned — ADP-008)

Cohere's `embed-multilingual-v3` is the recommended model for non-English
or mixed-language content. 1024 dims, 100+ languages, competitive quality.

```typescript
// src/adapters/self-hosted/CohereEmbedder.ts
import type { IEmbedder, EmbedQueryOpts } from "../../core/interfaces.ts";
import type { Observation, EmbeddingMap } from "../../core/types.ts";
import { stripPrivate } from "../../core/privacy.ts";

export type CohereInputType =
  | "search_document"   // for embedding obs to store
  | "search_query"      // for embedding search queries
  | "classification"
  | "clustering";

export class CohereEmbedder implements IEmbedder {
  private readonly model:   string;
  private readonly _dims:   number;
  private readonly apiKey:  string;

  constructor(config: {
    apiKey: string;
    model?: string;   // default: "embed-multilingual-v3.0"
    dims?:  number;   // default: 1024
  }) {
    this.apiKey = config.apiKey;
    this.model  = config.model ?? "embed-multilingual-v3.0";
    this._dims  = config.dims  ?? 1024;
  }

  async embed(obs: Observation): Promise<EmbeddingMap> {
    // Cohere supports input_type for better retrieval quality
    const [root, wing, room, drawer] = await this._batchEmbed([
      buildRootText(obs),
      buildWingText(obs),
      buildRoomText(obs),
      buildDrawerText(obs),
    ], "search_document");  // documents use search_document type

    return { root, wing, room, drawer };
  }

  async embedQuery(text: string, _opts?: EmbedQueryOpts): Promise<number[]> {
    const [vec] = await this._batchEmbed([text], "search_query");
    return vec;
  }

  modelId():    string { return `cohere/${this.model}`; }
  dimensions(): number { return this._dims; }

  private async _batchEmbed(
    texts:      string[],
    inputType:  CohereInputType,
  ): Promise<number[][]> {
    const resp = await fetch("https://api.cohere.com/v1/embed", {
      method: "POST",
      headers: {
        "Authorization": `Bearer ${this.apiKey}`,
        "Content-Type":  "application/json",
        "X-Client-Name": "ginapse-cf",
      },
      body: JSON.stringify({
        texts,
        model:       this.model,
        input_type:  inputType,
        embedding_types: ["float"],
      }),
    });

    if (!resp.ok) {
      const err = await resp.text();
      throw new Error(`Cohere embed failed: ${resp.status} ${err}`);
    }

    const data = await resp.json() as {
      embeddings: { float: number[][] };
    };

    return data.embeddings.float;
  }
}

// Re-export text builders (same as other embedders)
function buildRootText(obs: Observation): string {
  return [obs.title, obs.type, obs.project, obs.topic_key, stripPrivate(obs.content)]
    .filter(Boolean).join(" | ");
}
function buildWingText(obs: Observation): string {
  return [`project:${obs.project}`, `type:${obs.type}`, `scope:${obs.scope}`].join(" ");
}
function buildRoomText(obs: Observation): string {
  return [obs.room ? `room:${obs.room}` : "", obs.topic_key ?? "", obs.title]
    .filter(Boolean).join(" ");
}
function buildDrawerText(obs: Observation): string {
  return [
    stripPrivate(obs.content),
    obs.verbatim ? stripPrivate(obs.verbatim) : "",
  ].filter(Boolean).join("\n\n");
}
```

**Recommended use:**
```bash
# Multilingual projects (Spanish, French, German, Chinese, etc.)
COHERE_API_KEY=your-key \
npx ginapse-cf clickhouse-tei  # TEI can also serve multilingual models
# OR use CohereEmbedder directly:
COHERE_API_KEY=your-key \
EMBEDDER=cohere \
npx ginapse-cf clickhouse
```

**Note:** Cohere is a cloud API — each embed call goes to `api.cohere.com`.
For production with many agents, prefer self-hosted TEI with `multilingual-e5-large`
to avoid API costs and network latency.

---

## FallbackEmbedder spec (ADP-009)

Permite arrancar ginapse-cf sin ningún embedder configurado.
La búsqueda semántica queda desactivada — solo FTS5 keyword search.
Útil para desarrollo local rápido o entornos sin GPU/red.

```typescript
// src/adapters/local/FallbackEmbedder.ts
import type { IEmbedder, EmbedQueryOpts } from "../../core/interfaces.ts";
import type { Observation, EmbeddingMap } from "../../core/types.ts";

// FallbackEmbedder: all vectors are zeros.
// Semantic signal in hybrid v4 = 0 for all candidates → FTS5 only.
// Never installed into vector store (zeros would poison the index).
export class FallbackEmbedder implements IEmbedder {
  private readonly _dims: number;

  constructor(dims = 768) {
    this._dims = dims;
  }

  async embed(_obs: Observation): Promise<EmbeddingMap> {
    // Return zero vectors — GinapseCore detects this and skips vector.insert()
    const zero = new Array(this._dims).fill(0);
    return { root: zero, wing: zero, room: zero, drawer: zero };
  }

  async embedQuery(_text: string, _opts?: EmbedQueryOpts): Promise<number[]> {
    // Return zero vector — hybridV4 skips semantic signal when query is all-zero
    return new Array(this._dims).fill(0);
  }

  modelId():    string  { return "fallback/none"; }
  dimensions(): number  { return this._dims; }
  isFallback(): boolean { return true; }
}
```

**Detección en hybridV4:**
```typescript
// src/core/hybrid/index.ts — skip semantic signal if embedder is fallback
const isFallback = queryEmbedding.every(v => v === 0);
if (!isFallback) {
  // run semantic search
  const semanticHits = await vectors.query(queryEmbedding, "drawer", { topK: 20 });
  // ...
}
```

**Detección en GinapseCore.mem_save:**
```typescript
// src/core/ginapse.ts — skip vector.insert() for fallback
this.scheduler.schedule(async () => {
  const embeddings = await this.embedder.embed(obs);
  const isFallback = (this.embedder as any).isFallback?.() ?? false;
  if (!isFallback) {
    await this.vectors.insert(id, embeddings);
  }
  // relation detection and saliency refresh still run
  await this._detectRelations(obs, embeddings.drawer);
  await this._refreshSaliency(id);
});
```

**Uso:**
```bash
# Arrancar sin embedder — solo FTS5
npm run serve
# Si OLLAMA_URL y TEI_URL no están configurados → FallbackEmbedder automático

# Mensaje de arranque:
# [ginapse] ⚠ No embedder configured — running in FTS-only mode
# [ginapse] Semantic search disabled. R@5 ~70% (vs ~94% with embedder).
# [ginapse] Set OLLAMA_URL or TEI_URL to enable semantic search.
```

---

## pgvectorStore spec (ADP-004)

Para proyectos que ya usan PostgreSQL y quieren vector search nativo
via extensión `pgvector`, sin necesidad de Qdrant.

### Setup

```sql
-- Requiere: PostgreSQL 14+ con extensión pgvector
CREATE EXTENSION IF NOT EXISTS vector;

-- Tablas de vectores por nivel de palacio
CREATE TABLE IF NOT EXISTS vectors_root   (obs_id TEXT PRIMARY KEY, vector vector(768));
CREATE TABLE IF NOT EXISTS vectors_wing   (obs_id TEXT PRIMARY KEY, vector vector(768));
CREATE TABLE IF NOT EXISTS vectors_room   (obs_id TEXT PRIMARY KEY, vector vector(768));
CREATE TABLE IF NOT EXISTS vectors_drawer (obs_id TEXT PRIMARY KEY, vector vector(768));

-- Índices HNSW para búsqueda ANN rápida
CREATE INDEX IF NOT EXISTS idx_vectors_root_hnsw
  ON vectors_root   USING hnsw (vector vector_cosine_ops)
  WITH (m = 16, ef_construction = 64);

CREATE INDEX IF NOT EXISTS idx_vectors_wing_hnsw
  ON vectors_wing   USING hnsw (vector vector_cosine_ops)
  WITH (m = 16, ef_construction = 64);

CREATE INDEX IF NOT EXISTS idx_vectors_room_hnsw
  ON vectors_room   USING hnsw (vector vector_cosine_ops)
  WITH (m = 16, ef_construction = 64);

CREATE INDEX IF NOT EXISTS idx_vectors_drawer_hnsw
  ON vectors_drawer USING hnsw (vector vector_cosine_ops)
  WITH (m = 16, ef_construction = 64);
```

### Implementación

```typescript
// src/adapters/self-hosted/pgvectorStore.ts
import type { IVectorStore, VectorQueryOpts } from "../../core/interfaces.ts";
import type { EmbeddingMap, VectorMatch } from "../../core/types.ts";

type Level = "root" | "wing" | "room" | "drawer";

const TABLE: Record<Level, string> = {
  root:   "vectors_root",
  wing:   "vectors_wing",
  room:   "vectors_room",
  drawer: "vectors_drawer",
};

export class pgvectorStore implements IVectorStore {
  constructor(private pool: PgPool) {}

  async insert(id: string, embeddings: EmbeddingMap): Promise<void> {
    await Promise.all(
      (["root", "wing", "room", "drawer"] as Level[]).map(level =>
        this.pool.query(
          `INSERT INTO ${TABLE[level]} (obs_id, vector)
           VALUES ($1, $2::vector)
           ON CONFLICT (obs_id) DO UPDATE SET vector = EXCLUDED.vector`,
          [id, `[${embeddings[level].join(",")}]`]
        )
      )
    );
  }

  async query(
    embedding: number[],
    level:     Level,
    opts:      VectorQueryOpts,
  ): Promise<VectorMatch[]> {
    const vectorLiteral = `[${embedding.join(",")}]`;
    const threshold     = opts.threshold ?? 0;

    const result = await this.pool.query<{ obs_id: string; score: number }>(
      `SELECT obs_id,
              1 - (vector <=> $1::vector) AS score
       FROM ${TABLE[level]}
       WHERE 1 - (vector <=> $1::vector) >= $2
       ORDER BY vector <=> $1::vector   -- cosine distance ASC = similarity DESC
       LIMIT $3`,
      [vectorLiteral, threshold, opts.topK]
    );

    return result.rows.map(r => ({
      id:    r.obs_id,
      score: r.score,
    }));
  }

  async delete(ids: string[]): Promise<void> {
    if (ids.length === 0) return;
    const placeholders = ids.map((_, i) => `$${i + 1}`).join(", ");
    await Promise.all(
      (["root", "wing", "room", "drawer"] as Level[]).map(level =>
        this.pool.query(
          `DELETE FROM ${TABLE[level]} WHERE obs_id IN (${placeholders})`,
          ids
        )
      )
    );
  }

  async embedderVersion(): Promise<string> {
    return "pgvector/v1";
  }
}
```

### Entrypoint: postgres + pgvector + TEI

```typescript
// src/entrypoints/postgres-pgvector.ts
import { GinapseCore } from "../core/ginapse.ts";
import { PostgresStore } from "../adapters/self-hosted/PostgresStore.ts";
import { pgvectorStore } from "../adapters/self-hosted/pgvectorStore.ts";
import { TEIEmbedder } from "../adapters/self-hosted/TEIEmbedder.ts";
import { AsyncScheduler } from "../adapters/local/AsyncScheduler.ts";
import { InMemoryWorkingMemory } from "../adapters/local/InMemoryWorkingMemory.ts";
import { HttpServer } from "./http-server.ts";
import pkg from "pg";
const { Pool } = pkg;

async function main() {
  const pool = new Pool({ connectionString: process.env.DATABASE_URL });
  const store   = new PostgresStore(pool);
  const vectors = new pgvectorStore(pool);  // same pool, different tables
  const embedder = new TEIEmbedder({
    baseUrl: process.env.TEI_URL ?? "http://localhost:8080",
    dims:    parseInt(process.env.TEI_DIMS ?? "768"),
  });
  const port = parseInt(process.env.PORT ?? "7437");

  const health = await embedder.healthCheck();
  if (!health.ok) {
    console.error("[ginapse/pg] ✗ TEI unreachable");
    process.exit(1);
  }

  const core = new GinapseCore(
    store, vectors, embedder,
    new AsyncScheduler(),
    new InMemoryWorkingMemory(),
  );

  console.error(`[ginapse/pg] Postgres + pgvector + TEI ready`);
  await HttpServer.start(core, port);
}

main().catch(err => { console.error(err); process.exit(1); });
```

### Comparativa con otras opciones de vector

| Backend | Complejidad | RAM | Throughput | Nota |
|---|---|---|---|---|
| LanceDB (local) | ✅ Ninguna | ~50MB | Alto | Dev local, no distribuido |
| pgvector | 🟡 Extensión PG | ~400MB | Medio | Ya tienes Postgres |
| Qdrant | 🟠 Proceso extra | ~300MB | Alto | Mejor calidad ANN |
| ClickHouse usearch | ✅ Integrado | ~130MB | Alto | Recomendado self-hosted |
| Vectorize (CF) | ✅ Sin ops | Managed | Alto | Solo CF Workers |

---

## Variables de entorno por adapter

Referencia completa de las env vars que cada adapter consume:

### SQLiteStore / LanceDBStore / AsyncScheduler

```bash
ENGRAM_DB_PATH=~/.ginapse/ginapse.db     # ruta del fichero SQLite
ENGRAM_VECTORS_PATH=~/.ginapse/vectors  # directorio LanceDB
ENGRAM_PROJECT=my-project              # proyecto por defecto (si no se detecta)
```

### OllamaEmbedder

```bash
OLLAMA_URL=http://localhost:11434      # base URL del servidor Ollama
OLLAMA_MODEL=nomic-embed-text          # modelo de embedding
JSONVEC_URL=http://localhost:8082      # opcional: json2vec Phase 2/3
```

### TEIEmbedder

```bash
TEI_URL=http://localhost:8080          # base URL del servidor TEI
TEI_MODEL=BAAI/bge-base-en-v1.5       # informativo (TEI sirve 1 modelo)
TEI_DIMS=768                           # dimensiones del modelo
TEI_AUTO_EMBED=false                   # true = CH llama a TEI via UDF
CROSS_ENCODER_URL=http://localhost:8081 # opcional: reranker TEI
```

### ClickHouseStore

```bash
CLICKHOUSE_URL=http://localhost:8123   # HTTP API de ClickHouse
CLICKHOUSE_DB=ginapse                   # base de datos
CLICKHOUSE_USER=ginapse                 # usuario
CLICKHOUSE_PASSWORD=changeme           # contraseña
```

### ScyllaStore

```bash
SCYLLA_CONTACT_POINTS=scylla1,scylla2 # nodos del clúster (CSV)
SCYLLA_DC=datacenter1                  # datacenter local
SCYLLA_KEYSPACE=ginapse                 # keyspace
SCYLLA_USER=                           # usuario (opcional)
SCYLLA_PASSWORD=                       # contraseña (opcional)
```

### RedisWorkingMemory

```bash
REDIS_URL=redis://localhost:6379       # URL de conexión
REDIS_PASSWORD=                        # contraseña (incluir en URL o aquí)
WORKING_MEMORY_TTL_MS=1800000          # TTL en ms (default 30 min)
```

### PostgresStore / pgvectorStore

```bash
DATABASE_URL=postgres://user:pass@localhost:5432/db
```

### OpenAIEmbedder (planificado)

```bash
OPENAI_API_KEY=sk-...
OPENAI_MODEL=text-embedding-3-small
OPENAI_BASE_URL=https://api.openai.com/v1   # o Azure endpoint
```

### CohereEmbedder (planificado)

```bash
COHERE_API_KEY=...
COHERE_MODEL=embed-multilingual-v3.0
```

### Selección automática de embedder

```typescript
// src/entrypoints/env.ts — lógica de selección automática:
export function selectEmbedder(env: NodeJS.ProcessEnv): IEmbedder {
  if (env.COHERE_API_KEY) {
    console.error("[ginapse] Embedder: Cohere", env.COHERE_MODEL);
    return new CohereEmbedder({ apiKey: env.COHERE_API_KEY, model: env.COHERE_MODEL });
  }
  if (env.OPENAI_API_KEY) {
    console.error("[ginapse] Embedder: OpenAI", env.OPENAI_MODEL);
    return new OpenAIEmbedder({ apiKey: env.OPENAI_API_KEY, model: env.OPENAI_MODEL });
  }
  if (env.TEI_URL) {
    console.error("[ginapse] Embedder: TEI", env.TEI_URL);
    return new TEIEmbedder({ baseUrl: env.TEI_URL, dims: parseInt(env.TEI_DIMS ?? "768") });
  }
  if (env.OLLAMA_URL) {
    console.error("[ginapse] Embedder: Ollama", env.OLLAMA_URL);
    return new OllamaEmbedder({ model: env.OLLAMA_MODEL ?? "nomic-embed-text", baseUrl: env.OLLAMA_URL });
  }
  console.error("[ginapse] ⚠ No embedder configured — FTS-only mode");
  return new FallbackEmbedder();
}
```

---

## Integrar un adapter en un entrypoint

Una vez implementado el adapter, el último paso es conectarlo en un entrypoint
para que los agentes puedan usarlo.

### Plantilla mínima de entrypoint

```typescript
// src/entrypoints/my-backend.ts
#!/usr/bin/env node
import { GinapseCore } from "../core/ginapse.ts";
import { MyStore } from "../adapters/my-backend/MyStore.ts";
import { MyVectorStore } from "../adapters/my-backend/MyVectorStore.ts";
import { AsyncScheduler } from "../adapters/local/AsyncScheduler.ts";
import { InMemoryWorkingMemory } from "../adapters/local/InMemoryWorkingMemory.ts";
import { selectEmbedder } from "./env.ts";
import { HttpServer } from "./http-server.ts";

async function main() {
  // 1. Configuración desde env vars
  const port = parseInt(process.env.PORT ?? "7437");

  // 2. Instanciar adapters
  const store   = new MyStore(/* config from env */);
  const vectors = new MyVectorStore(/* config from env */);
  const embedder  = selectEmbedder(process.env);  // auto-selección
  const scheduler = new AsyncScheduler();
  const wm        = new InMemoryWorkingMemory();   // o Redis si aplica

  // 3. Conectar si necesario (Redis, ScyllaDB)
  if ("connect" in store) await (store as any).connect();

  // 4. Instanciar core
  const core = new GinapseCore(store, vectors, embedder, scheduler, wm);

  // 5. Log de arranque
  console.error(`[ginapse/my-backend] ready on :${port}`);
  console.error(`[ginapse/my-backend] embedder: ${embedder.modelId()}`);

  // 6. Arrancar servidor HTTP + MCP/SSE
  await HttpServer.start(core, port);

  // 7. Graceful shutdown
  const shutdown = async () => {
    if ("disconnect" in store) await (store as any).disconnect();
    process.exit(0);
  };
  process.on("SIGINT",  shutdown);
  process.on("SIGTERM", shutdown);
}

main().catch(err => { console.error(err); process.exit(1); });
```

### Añadir script a package.json

```json
{
  "scripts": {
    "my-backend": "tsx src/entrypoints/my-backend.ts"
  },
  "optionalDependencies": {
    "my-backend-client": "^1.0.0"
  }
}
```

### Añadir al docker-compose

```yaml
# docker/docker-compose.my-backend.yml
services:
  my-backend-db:
    image: my-backend:latest
    container_name: ginapse-my-backend
    healthcheck:
      test: ["CMD", "..."]
      interval: 10s
      retries: 5

  ginapse:
    image: node:20-alpine
    command: ["npx", "tsx", "src/entrypoints/my-backend.ts"]
    environment:
      MY_BACKEND_URL: http://my-backend-db:PORT
      TEI_URL:        http://tei:80
      PORT:           "7437"
    depends_on:
      my-backend-db:
        condition: service_healthy
```

### Documentar en SETUP.md

```markdown
## Self-hosted: My Backend

### Prerequisites
\`\`\`bash
docker run -d --name my-backend ...
\`\`\`

### Apply schema
\`\`\`bash
# Si tiene migración:
cat migrations/001_init_mybackend.sql | my-backend-cli
\`\`\`

### Start
\`\`\`bash
MY_BACKEND_URL=... TEI_URL=... npm run my-backend
\`\`\`
```

---

## Resumen de secciones por adapter

| Sección | IStore | IVectorStore | IEmbedder | IWorkingMemory | IScheduler |
|---|---|---|---|---|---|
| Interface completa | ✅ | ✅ | ✅ | ✅ | ✅ |
| Step-by-step | ✅ TiDB | ✅ Weaviate | ✅ OpenAI + Cohere | ✅ Upstash | ✅ Rate-limited |
| Pitfalls | ✅ (P1-P10) | ✅ (P1-P6) | ✅ (P6) | — | — |
| Contract tests | ✅ (ADP-006) | — | — | — | — |
| Env vars | ✅ | ✅ | ✅ | ✅ | — |
| Entrypoint template | ✅ | — | — | — | — |

---

## Pending adapter tasks (actualizado)

| # | Task | Priority | Done |
|---|---|---|---|
| ADP-001 | PostgresStore: complete v0.2 fields (SDD-001 TASK-001) | 🔴 HIGH | ⬜ |
| ADP-002 | OpenAIEmbedder: implementar y añadir a selectEmbedder() | 🟡 MEDIUM | ⬜ |
| ADP-003 | CohereEmbedder: implementar (spec en este SDD) | 🟡 MEDIUM | ⬜ |
| ADP-004 | pgvectorStore: implementar (spec en este SDD) | 🟢 LOW | ⬜ |
| ADP-005 | WeaviateStore: implementar | 🟢 LOW | ⬜ |
| ADP-006 | tests/adapter-contract.ts: crear (spec en este SDD) | 🟠 HIGH | ⬜ |
| ADP-007 | TiDBStore: tests de integración completos | 🟢 LOW | ⬜ |
| ADP-008 | CohereEmbedder: entry en selectEmbedder() + docs | 🟡 MEDIUM | ⬜ |
| ADP-009 | FallbackEmbedder: implementar y detectar en hybridV4 | 🟠 MEDIUM | ⬜ |
| ADP-010 | BatchScheduler: añadir a entrypoints locales (OPT-02) | 🟠 MEDIUM | ⬜ |
| ADP-011 | RateLimitedScheduler: para entornos con API de pago | 🟢 LOW | ⬜ |
| ADP-012 | UpstashWorkingMemory: para CF Workers (alternativa a DO) | 🟡 MEDIUM | ⬜ |
| ADP-013 | postgres-pgvector entrypoint (spec en este SDD) | 🟢 LOW | ⬜ |
| ADP-014 | selectEmbedder() auto-selector en env.ts | 🟠 MEDIUM | ⬜ |
