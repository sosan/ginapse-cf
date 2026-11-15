# SDD-019 — FAQ & Decision Guide

**Scope:** All versions  
**Theme:** Common questions, when to use what, architectural decisions explained  
**Status:** ✅ Living document — update as questions arise

---

## Frequently asked questions

---

### Q1: Should I use Ollama or TEI?

**Use TEI if:**
- You're deploying self-hosted (VPS, docker-compose)
- You have multiple agents writing simultaneously
- Your content is multilingual
- You want Prometheus metrics
- You care about RAM usage

**Use Ollama if:**
- You're running locally on a developer machine
- You want the simplest possible setup
- You need GPU acceleration via Ollama's model management

```
Comparison:
                    Ollama          TEI CPU
RAM (bge-base)      ~500MB          ~130MB
Batching            Manual          Automatic
Multilingual        Limited         Full (e5-multilingual)
Prometheus          ❌              ✅
Cold start          ~3s             ~30s (model download)
HTTP API            OpenAI-like     TEI-specific
```

**Bottom line:** For production self-hosted, TEI. For local development, Ollama.

---

### Q2: Should I use ClickHouse alone or ClickHouse + ScyllaDB?

**ClickHouse alone if:**
- You have < 10 agents writing simultaneously
- Single developer or small team
- You want the simplest possible self-hosted stack

**ClickHouse + ScyllaDB if:**
- You have 10-100+ agents writing simultaneously
- `reinforce()` latency matters (called on every search hit)
- You need distributed writes across DCs
- You're storing millions of search log entries

```
The bottleneck is reinforce() and logSearch():
  ClickHouse alone: ~10ms per reinforce (ReplacingMergeTree merge overhead)
  With ScyllaDB:    ~1ms per reinforce (atomic counter, no merge needed)

At 50 agents × 10 searches/session = 500 reinforce() calls/session
  ClickHouse: 500 × 10ms = 5 seconds of write pressure
  ScyllaDB:   500 × 1ms  = 0.5 seconds
```

---

### Q3: Do I need Redis for working memory?

**No, if:**
- Single agent, single machine
- Ginapse-cf restarts are rare (local dev)
- Working memory TTL of 30min is acceptable
- You're using Cloudflare Workers (uses Durable Objects instead)

**Yes, if:**
- Multiple ginapse-cf instances sharing session state
- You want working memory to survive process restarts
- You have many concurrent sessions with staged saves

**The default `InMemoryWorkingMemory` is fine for:**
- Local MCP stdio usage (one agent, one process)
- Development and testing
- Self-hosted with a single ginapse-cf instance

---

### Q4: What's the difference between `topic_key` and `room`?

```
topic_key: "architecture/auth-jwt-decision"
           └──────────┘ └─────────────────┘
           room prefix      specific topic

room:      "architecture"  ← extracted from topic_key prefix
```

`topic_key` is the full stable identifier for an evolving topic.
`room` is the topic family — used for grouping and vector indexing.

Use `topic_key` when the agent wants to **upsert** — saves with the same
`topic_key` in the same project/scope update the existing memory instead of
creating a new one.

```typescript
// First save:
await mem_save({ topic_key: "architecture/auth-jwt", content: "Initial design" })
// → creates obs-123

// Later revision:
await mem_save({ topic_key: "architecture/auth-jwt", content: "Updated to RS256" })
// → updates obs-123, revision_count++
// → does NOT create obs-456

// Different topic:
await mem_save({ topic_key: "bug/auth-nil-panic", content: "Fixed nil pointer" })
// → creates obs-456 (different topic_key)
```

---

### Q5: When should the agent call `mem_pin`?

Call `mem_pin(id, true)` for observations that should **never be automatically
archived**, regardless of how old they get or how infrequently they're accessed.

**Good candidates for pinning:**

```
✅ Core architectural invariants
   "We use hexagonal architecture — no direct infrastructure deps in core"

✅ Security decisions
   "All auth via RS256 JWT — HS256 is forbidden"

✅ Credential/secret locations
   "DB password in Vault at secret/prod/db — never in .env"

✅ Hard-won lessons
   "Never use ORM for batch operations — always raw SQL for > 100 rows"

✅ Project-defining decisions
   "We don't use microservices — monolith first"
```

**Don't pin:**
```
❌ Observations that will naturally stay relevant (architecture has 90-day stability)
❌ Bugfixes (they get low saliency anyway — archiving is fine)
❌ Discoveries that got superseded by decisions
❌ Everything — pinning loses meaning if overused
```

**Rule of thumb:** If you'd write it in a DECISIONS.md or ADR file,
pin it. Everything else can decay naturally.

---

### Q6: What's the difference between soft delete, archive, and hard delete?

```
Soft delete  (mem_delete, hard=false):
  → deleted_at = now
  → Agent explicitly removed it ("this was wrong, remove it")
  → Excluded from all searches
  → Kept for audit trail
  → Not recoverable via normal tools

Archive (automatic via decay job):
  → archived_at = now
  → Memory faded naturally (low strength AND low saliency)
  → Excluded from mem_search
  → Still retrievable via mem_get_observation(id)
  → Can "unarchive" by increasing strength (any mem_search hit)

Hard delete (mem_delete, hard=true):
  → Row removed from store
  → Vector removed from index
  → No trace remains
  → Use for GDPR compliance or accidental credential saves
```

---

### Q7: Why does `mem_save` return before embedding is done?

Embedding is the slow part (~80-200ms). If `mem_save` waited for embedding,
agents would experience 100-200ms latency on every save — noticeable in
interactive sessions.

The tradeoff:
```
mem_save returns in ~3ms  (only SQLite/D1 write)
Embedding happens async   (~100ms, in background)

Consequence:
  mem_search IMMEDIATELY after mem_save may not find the new observation
  via semantic signal. FTS5 finds it immediately.
  After ~100ms, semantic also finds it.

This is acceptable because:
  1. Agents don't immediately search for what they just saved
  2. FTS5 covers keyword retrieval immediately
  3. The agent already knows what it just saved
```

If you need to guarantee embedding before proceeding:
```typescript
// Pattern: save → wait → search
const result = await mem_save(input);
await new Promise(r => setTimeout(r, 300));  // wait for async embed
const found  = await mem_search({ query: input.title });
```

---

### Q8: How does semantic dedup work with topic_key upserts?

They're complementary, not competing:

```
topic_key upsert (exact match):
  Same topic_key + same project + same scope → update existing
  Fast: single DB query
  Use when: agent explicitly tracks a topic over time

Semantic dedup (similarity match):
  Different title/content but similar meaning → reinforce existing
  Slower: requires vector query
  Use when: same insight re-discovered in different sessions
```

Priority order in `mem_save`:
```
1. Check topic_key → upsert if found
2. Check content hash → exact dedup if found
3. Check semantic similarity → reinforce if similar
4. Create new observation
```

If you want to bypass semantic dedup for a specific save:
```typescript
await mem_save({ ..., skip_dedup: true });
// Skips step 3 only — topic_key and hash dedup still active
```

---

### Q9: Which embedder model should I use?

```
For English-only content:
  BAAI/bge-base-en-v1.5   (768 dims, 130MB)  ← recommended default
  BAAI/bge-large-en-v1.5  (1024 dims, 330MB) ← if quality matters most

For multilingual content (Spanish, French, German, etc.):
  intfloat/multilingual-e5-large  (1024 dims, 560MB)  ← best quality
  intfloat/multilingual-e5-small  (384 dims, 120MB)   ← if RAM is limited

For long documents (code files, long verbatim):
  nomic-ai/nomic-embed-text-v1.5  (768 dims, 130MB, 8192 token context)
  ← best for code-heavy projects

For the highest quality (when RAM/speed not a constraint):
  BAAI/bge-large-en-v1.5 + cross-encoder reranking (v0.4)
```

**Dimension implications:**
Changing dimensions requires recreating vector indexes:
```bash
# If switching from 768 to 1024 dims:
# 1. Drop old indexes
# 2. Create new indexes with correct dimensions
wrangler vectorize create ginapse-drawer-new --dimensions=1024 --metric=cosine

# 3. Re-embed all observations (rehydrate-vectors)
npx ginapse-cf rehydrate-vectors --all
```

---

### Q10: Can I run ginapse-cf without Ollama/TEI?

Yes. Without an embedder:
- `mem_search` works via FTS5 keyword search only (~70% R@5)
- Semantic signal is disabled (Signal 2 in hybrid v4)
- Temporal and preference signals still work
- Decay, saliency, working memory all work

Configure:
```bash
# No OLLAMA_URL or TEI_URL set
npm run serve
# → FallbackEmbedder used (all embed calls are no-ops)
# → Vector store remains empty
# → FTS5 only retrieval
```

**FallbackEmbedder** (not yet implemented — SDD-015 task):
```typescript
class FallbackEmbedder implements IEmbedder {
  async embed(_obs: Observation): Promise<EmbeddingMap> {
    const zero = new Array(768).fill(0);
    return { root: zero, wing: zero, room: zero, drawer: zero };
  }
  async embedQuery(_text: string): Promise<number[]> {
    return new Array(768).fill(0);
  }
  modelId():    string { return "fallback/none"; }
  dimensions(): number { return 768; }
}
```

---

### Q11: How do I migrate from Ginapse (original) to ginapse-cf?

Ginapse original stores data in `~/.ginapse/ginapse.db`.
ginapse-cf uses the same location and a compatible-but-extended schema.

```bash
# 1. Back up original
cp ~/.ginapse/ginapse.db ~/.ginapse/ginapse.db.backup

# 2. Apply v0.2 migration (adds new columns with safe defaults)
sqlite3 ~/.ginapse/ginapse.db < migrations/003_v0.2.sql

# 3. The original observations are now accessible via ginapse-cf
npm run stats  # should show your existing observation count

# 4. Rehydrate vectors (Ginapse original has no vectors)
npx ginapse-cf rehydrate-vectors
# This embeds all existing observations and populates LanceDB
```

**Compatibility notes:**
- Sessions from Ginapse original are readable
- Relations are preserved
- The `saliency`, `pinned`, `evidence_count` fields default to safe values
- FTS5 index is rebuilt automatically by SQLite on next write

---

### Q12: How does the Palace structure map to search?

```
Observation:
  project:   "my-app"           ← wing
  room:      "architecture"     ← room (from topic_key prefix)
  content:   "JWT uses RS256"   ← drawer

Vectors generated:
  VEC_WING:   embedding("project:my-app type:architecture")
  VEC_ROOM:   embedding("room:architecture architecture/auth-jwt")
  VEC_DRAWER: embedding("JWT uses RS256 ← full content")
  VEC_ROOT:   embedding("all fields concatenated")

Queries use:
  drawer level → semantic content search (default)
  wing level   → project/identity search (v0.4+)
  room level   → topic family search (v0.4+)
  root level   → global similarity (mem_compare)
```

**Why 4 indexes?**
Because similarity at different levels means different things:
- High wing similarity → same project → not necessarily same topic
- High room similarity → same topic family → probably related
- High drawer similarity → same content meaning → definitely related
- High root similarity → globally similar → could be anything

`mem_compare` uses root-level similarity to compute global divergence,
then checks wing/room/drawer to identify WHERE they diverge.

---

### Q13: What happens if ScyllaDB is down?

`HybridStore` routes writes to ScyllaDB and reads to ClickHouse.
If ScyllaDB is down:

```
mem_save:    → ClickHouse write succeeds (obs stored)
              → Scylla decay init fails → error logged, obs still saved
              → Scylla vector init skipped → reinforce() will fail later

mem_search:  → ClickHouse reads succeed (FTS + vectors work)
              → Scylla preference patterns unavailable → 0 results for signal 4
              → Hybrid v4 works with 4/5 signals

reinforce(): → Scylla counter fails → strength not updated
              → Spaced repetition degraded until Scylla recovers

logSearch(): → Scylla write fails → preference patterns stale
```

**Resilience pattern:**
```typescript
// In HybridStore — fail-open for ScyllaDB operations
async reinforce(id: string): Promise<void> {
  try {
    const decay = await this.scylla.getDecayState(id);
    await this.scylla.reinforce(id, decay?.strength ?? 1.0);
  } catch (err) {
    // Scylla unavailable — log and continue
    console.error("[hybrid] ScyllaDB reinforce failed:", err);
    // Fallback: update ClickHouse directly (slower but correct)
    await this.ch.reinforce(id);
  }
}
```

---

### Q14: How do I test my MCP tools without an agent?

Three ways:

**Option A: CLI tools**
```bash
npm run save "Test observation" "What: testing. Why: need to verify. Where: here."
npm run search "testing"
npm run stats
npm run doctor my-project
```

**Option B: HTTP API**
```bash
# Start HTTP server
npm run serve &

# Test tools
curl -X POST http://localhost:7437/api/save \
  -H "Content-Type: application/json" \
  -d '{"title":"Test","type":"discovery","content":"Testing","project":"test","session_id":"s1"}'

curl -X POST http://localhost:7437/api/search \
  -H "Content-Type: application/json" \
  -d '{"query":"testing","project":"test"}'
```

**Option C: MCP Inspector**
```bash
# Use Anthropic's MCP Inspector
npx @modelcontextprotocol/inspector npx tsx src/entrypoints/local.ts mcp
# Opens browser UI to test all tools interactively
```

---

### Q15: Why not use pgvector instead of LanceDB/Vectorize/ClickHouse?

pgvector is a good choice when:
- You're already running PostgreSQL
- You want a single system for relational + vector data

We support Postgres via `PostgresStore` + `QdrantStore`.
A `pgvectorStore` adapter (implementing IVectorStore on top of pgvector)
is planned but not yet implemented (SDD-011 ADP-04).

The reason ClickHouse is the recommended self-hosted option over Postgres+pgvector:
```
ClickHouse + usearch:  ~130MB RAM for vectors, HNSW built-in, columnar compression
Postgres + pgvector:   ~400MB RAM for vectors, HNSW via extension, row storage

For 10k observations:
  ClickHouse vectors:  ~40MB compressed
  pgvector:           ~120MB
```

For teams already on Postgres, pgvector is the better choice.
For new deployments, ClickHouse unified is simpler (one process).

---

### Q16: How do I handle observations that should be scoped to a person, not a project?

Use `scope: "personal"`:

```typescript
await mem_save({
  title:   "My preferred code style",
  type:    "learning",
  content: "I prefer functional patterns over OOP for data transformation",
  scope:   "personal",  // ← not project-specific
  project: "any-project",  // still required for routing
  session_id,
});
```

Personal-scoped observations:
- Appear in search when `scope: "personal"` or `scope: "all"` is specified
- Excluded from search when `scope: "project"` (the default)
- Still appear in `mem_context()` for any project this agent works on
- Never synced to cloud (treated as `privacy: "local"`)

---

## Decision flowchart

### "Which deployment should I use?"

```
Do you want zero infrastructure management?
  YES → Cloudflare Workers
  NO  ↓

Do you have < 5 agents?
  YES → ClickHouse + TEI (single DC)
  NO  ↓

Do you have agents in multiple datacenters?
  YES → ScyllaDB cluster + ClickHouse/region + TEI/region
  NO  ↓

Do you have 10-100 agents in one DC?
  YES → ClickHouse + ScyllaDB + TEI + Redis (single DC full stack)
  NO  → ClickHouse + TEI (single DC, simpler)
```

### "Which embedder model should I use?"

```
Is content multilingual?
  YES → intfloat/multilingual-e5-large (or small if RAM < 1GB)
  NO  ↓

Does content include long code files (> 512 tokens)?
  YES → nomic-ai/nomic-embed-text-v1.5 (8192 token context)
  NO  ↓

Do you have > 500MB RAM available for TEI?
  YES → BAAI/bge-base-en-v1.5 (768 dims, balanced)
  NO  → BAAI/bge-small-en-v1.5 (384 dims, smaller)
```

### "Should I pin this memory?"

```
Would I write this in an Architecture Decision Record (ADR)?
  YES → pin it

Is it a security-critical decision or credential location?
  YES → pin it

Is it a core project constraint that never changes?
  YES → pin it

Will it naturally be re-discovered if forgotten?
  YES → don't pin, let it decay

Is it a bugfix or discovery?
  YES → don't pin, archive naturally
```
