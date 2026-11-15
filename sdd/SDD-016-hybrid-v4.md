# SDD-016 — Hybrid v4 Retrieval Deep Dive

**Scope:** All versions  
**Theme:** How the 5-signal retrieval pipeline works, how to tune it, MemPalace integration  
**Status:** ✅ Implemented — needs benchmarking and tuning

---

## Origin: MemPalace hybrid v4

MemPalace published a retrieval pipeline achieving 96.6% R@5 on LongMemEval
without any LLM calls. Their hybrid v4 combines:

1. Semantic search (bi-encoder)
2. Keyword boosting
3. Temporal-proximity boosting
4. Preference-pattern extraction

We extend this with two additional signals:
5. Decay × saliency weight (v0.2)
6. Graph relation degree boost (v0.4, planned)

---

## Signal architecture

```
mem_search(query)
    │
    ├─ embedder.embedQuery(query)         → query vector (drawer level)
    │
    ├─ Signal 1: FTS keyword ─────────────────────────────────────────
    │   store.search(query, { project, limit: 20 })
    │   Backend: SQLite FTS5 / D1 FTS5 / ClickHouse tokenbf_v1
    │   Returns: [(obs, bm25_rank)] sorted by BM25 DESC
    │   Weight: 0.30
    │
    ├─ Signal 2: Semantic (drawer) ───────────────────────────────────
    │   vectors.query(queryEmb, "drawer", { topK: 20 })
    │   Backend: LanceDB / Vectorize / ClickHouse usearch HNSW
    │   Returns: [(obs_id, cosine_score)] sorted by similarity DESC
    │   Weight: 0.35
    │
    ├─ Signal 3: Temporal proximity ──────────────────────────────────
    │   Anchor = top semantic result
    │   Find obs within ±7 days of anchor.created_at
    │   Score = 1 / (1 + |days_diff|)
    │   Weight: 0.20
    │
    ├─ Signal 4: Preference patterns ────────────────────────────────
    │   store.getPreferences(project, since=now-30days)
    │   Boost types/topic_families frequently searched
    │   Weight: additive 0-0.05
    │
    └─ Signal 5: Decay × saliency (v0.2) ────────────────────────────
        obs.strength × obs.saliency
        Weight: additive 0-0.10
```

---

## RRF fusion

Reciprocal Rank Fusion combines ranked lists into a single score.

### Formula

```
RRF_score(obs) = Σ_signal ( weight_signal / (K + rank_signal(obs)) )

where:
  K = 60          (standard constant — dampens top-rank advantage)
  rank = 1-based position in that signal's sorted list
  obs not in signal = rank = ∞ (score contribution = 0)
```

### Example calculation

```
Observation: obs-123 "JWT uses RS256"

Signal 1 (FTS5):    rank=2, weight=0.30  → 0.30 / (60+2)  = 0.00484
Signal 2 (Semantic): rank=1, weight=0.35  → 0.35 / (60+1)  = 0.00574
Signal 3 (Temporal): rank=5, weight=0.20  → 0.20 / (60+5)  = 0.00308
Signal 4 (Prefs):    boost=0.03 (architecture frequently searched)
Signal 5 (Decay):    strength=0.85 × saliency=0.78 × 0.10 = 0.00663

Total score = 0.00484 + 0.00574 + 0.00308 + 0.03 + 0.00663 = 0.05029
```

### K constant sensitivity

Higher K = less aggressive rank fusion (top ranks have less advantage).
Lower K = top ranks dominate more.

```
K=10:  #1 contributes 0.091, #10 contributes 0.050 (1.82× difference)
K=60:  #1 contributes 0.016, #10 contributes 0.014 (1.14× difference)
K=100: #1 contributes 0.010, #10 contributes 0.009 (1.08× difference)
```

Current K=60 is the research standard for multi-signal fusion.
Lowering K (e.g. K=30) benefits observations that rank #1 in any single signal.

---

## Signal 1: FTS5 keyword search

### SQLite FTS5 implementation

```sql
-- Search across all text fields
SELECT o.*,
       snippet(observations_fts, 1, '[', ']', '...', 20) as _excerpt,
       bm25(observations_fts) as _rank
FROM observations_fts
JOIN observations o ON o.rowid = observations_fts.rowid
WHERE observations_fts MATCH ?
  AND o.deleted_at IS NULL
  AND o.archived_at IS NULL
ORDER BY _rank        -- BM25 score (negative in SQLite, lower = better)
LIMIT 20
```

**FTS5 virtual table columns** (all indexed):
- `title` — agent-written title (most important for exact match)
- `content` — What/Why/Where/Learned content
- `verbatim` — raw code/output (MemPalace layer)
- `topic_key` — "architecture/auth-jwt"
- `type` — "bugfix", "architecture", etc.
- `room` — topic family

**BM25 tuning:**
```sql
-- FTS5 column weights (higher = more important)
-- Default: all columns equal weight
-- Custom: title gets 3× weight
CREATE VIRTUAL TABLE observations_fts USING fts5(
  title,
  content,
  verbatim,
  topic_key,
  type,
  room,
  content='observations',
  content_rowid='rowid',
  tokenize='unicode61',
  -- Column weights: title=3, content=2, verbatim=1, rest=1
  -- Not directly configurable in FTS5 — use bm25(fts, 3, 2, 1, 1, 1, 1)
);

-- In query:
bm25(observations_fts, 3.0, 2.0, 1.0, 1.0, 1.0, 1.0) as _rank
```

### ClickHouse tokenbf_v1 implementation

```sql
-- ClickHouse uses bloom filters for fast pre-filtering
-- then hasToken() for exact keyword matching
SELECT *,
  (multiSearchAny(lower(title),   ['${term}']) * 2 +
   multiSearchAny(lower(content), ['${term}'])) AS _score
FROM observations FINAL
WHERE hasToken(title, '${term}')
   OR hasToken(content, '${term}')
   AND deleted_at = 0 AND archived_at = 0
ORDER BY _score DESC
LIMIT 20
```

**Bloom filter sizing:**
```sql
-- tokenbf_v1(bloom_size, hash_functions, seed)
-- Current: tokenbf_v1(8192, 3, 0)  -- 8KB per granule, 3 hash functions
-- For larger datasets: tokenbf_v1(32768, 4, 0)  -- 32KB, 4 hash functions
```

---

## Signal 2: Semantic search (drawer level)

The drawer embedding captures the semantic meaning of content + verbatim.
Queries at drawer level find conceptually similar observations even without
keyword overlap.

### Why drawer level for queries

```
Query: "auth security issues"

Drawer vector matches:
  "JWT uses RS256"              (cosine 0.87) ← correct
  "Token validation middleware" (cosine 0.82) ← correct
  "N+1 query in UserList"      (cosine 0.31) ← irrelevant

Wing vector matches (if queried at wing level):
  All observations from "my-app" project     ← wrong — project scope, not content
```

### Threshold filtering

```typescript
// Vector query with minimum similarity threshold
const results = await vectors.query(queryEmb, "drawer", {
  topK:      20,
  threshold: 0.65,  // minimum cosine similarity
  // Below 0.65: probably not semantically related
  // Too high (>0.90): misses paraphrases and related concepts
});
```

**Threshold recommendations:**
```
English content only (bge-base):  threshold=0.70
Multilingual (e5-multilingual):   threshold=0.60  (lower dim space)
After json2vec Phase 2:           threshold=0.75  (more precise space)
```

---

## Signal 3: Temporal proximity

### Rationale

Memory is temporally clustered. If you found an observation about "auth",
nearby observations in time are likely also about auth — from the same work session.

```
Query: "JWT security"
Top semantic hit: obs-123, created 2025-05-01 14:23

Temporal neighbors:
  obs-124  created 2025-05-01 14:31  (+8 min)   score=0.94
  obs-125  created 2025-05-01 15:45  (+82 min)  score=0.58
  obs-126  created 2025-05-02 09:00  (+18.6h)   score=0.05
```

### Score formula

```typescript
const daysDiff = Math.abs(obs.created_at - anchor.created_at) / 86_400_000;
const score    = 1 / (1 + daysDiff);

// Score decay:
// same day (0 days):  1.0
// 1 day:              0.5
// 7 days:             0.125
// 30 days:            0.032
```

### Implementation detail

Temporal proximity requires knowing the anchor observation — which means
semantic search (Signal 2) must run first:

```typescript
async function hybridV4(input: HybridV4Input) {
  // Parallel: FTS5 + Semantic
  const [ftsResults, semanticMatches, preferences] = await Promise.all([
    store.search(query, { project, limit: 20 }),
    vectors.query(queryEmbedding, "drawer", { topK: 20 }),
    store.getPreferences(project, since30days),
  ]);

  // Sequential: Temporal needs semantic anchor
  const anchor = await store.getById(semanticMatches[0]?.id);
  const temporalScores = anchor
    ? await computeTemporalScores(anchor, store)
    : new Map<string, number>();
  // ...
}
```

**Optimization:** Cache the temporal scores for the anchor in working memory.
Same anchor + same time window = same temporal scores within a session.

---

## Signal 4: Preference patterns

### How preferences are learned

Every `mem_search` call logs to `search_log`:
```typescript
await store.logSearch(query, project, resultTypes);
// result_types: ["architecture", "bugfix"] — what types were returned
```

After 30 days of searches, patterns emerge:
```
Project "my-app" search patterns:
  architecture: 45% of searches
  bugfix:       30% of searches
  config:       15% of searches
  learning:     10% of searches
```

### Preference boost application

```typescript
// Get preference patterns for last 30 days
const preferences = await store.getPreferences(project, Date.now() - 30 * 86_400_000);
const maxAccess   = Math.max(...preferences.map(p => p.access_count), 1);

// Build boost map
const preferenceBoost = new Map<string, number>();
for (const pref of preferences) {
  const normalized = pref.access_count / maxAccess;  // 0-1
  preferenceBoost.set(pref.obs_type, normalized * 0.05);  // max 0.05 additive boost
}

// Apply in scoring
const prefKey   = obs.type;
const prefBoost = preferenceBoost.get(prefKey) ?? 0;
```

**Effect:** If you've been searching for "architecture" decisions all sprint,
architecture observations get a ~5% score boost in future searches.

---

## Signal 5: Decay × saliency (v0.2)

### Rationale

Observations that are both strongly retained (high strength) and importantly
central (high saliency) should rank higher than equally relevant but
peripheral/forgotten observations.

```typescript
const decayBoost = obs.strength * obs.saliency * 0.10;  // max 0.10 additive

// Examples:
// pinned architecture (strength=0.8, saliency=1.0):  boost = 0.08
// old discovery (strength=0.2, saliency=0.2):        boost = 0.004
// recent bugfix (strength=0.9, saliency=0.5):        boost = 0.045
```

**Important:** This signal is additive and small (max 0.10).
It breaks ties and provides slight ranking pressure — it does NOT override
strong keyword or semantic matches.

---

## Weight tuning

### Current weights

```typescript
const weights = {
  fts:       0.30,
  semantic:  0.35,
  temporal:  0.20,
  preference: 0.05,  // additive (not RRF)
  decay:     0.10,   // additive (not RRF)
};
```

### Tuning methodology

Use the eval framework (SDD-006) to measure impact of weight changes:

```bash
# 1. Baseline measurement
npm run eval my-project -- --output baseline.json

# 2. Change weights in src/core/hybrid/index.ts
# e.g. increase temporal weight to 0.30, reduce semantic to 0.25

# 3. Measure again
npm run eval my-project -- --output new-weights.json

# 4. Compare
npx ginapse-cf eval-compare baseline.json new-weights.json
```

### Known good weight variations

| Scenario | FTS | Semantic | Temporal | Notes |
|---|---|---|---|---|
| Default (balanced) | 0.30 | 0.35 | 0.20 | Good all-around |
| Code-heavy projects | 0.25 | 0.45 | 0.20 | Verbatim search more useful |
| Documentation-heavy | 0.35 | 0.30 | 0.20 | Keyword search more useful |
| Long-running projects | 0.30 | 0.35 | 0.15 | Temporal less relevant for old obs |
| Sprint-focused | 0.25 | 0.30 | 0.35 | Current sprint context matters most |

---

## Palace-level search routing

Different query types should use different palace levels:

```typescript
// "What did we decide about auth?"  → drawer (content meaning)
const queryEmb = await embedder.embedQuery(query, { level: "drawer" });

// "What did team-x work on?"  → wing (project/agent identity)
const queryEmb = await embedder.embedQueryAtLevel(query, "wing");

// "What architecture decisions exist?" → room (topic family)
const queryEmb = await embedder.embedQueryAtLevel(query, "room");

// "Find anything related to this observation" → root (global)
const queryEmb = await embedder.embedQueryAtLevel(obsContent, "root");
```

**Current state:** All queries use drawer level. Level routing is a v0.4/v0.5 feature
that requires `embedQueryAtLevel()` on IEmbedder.

---

## Progressive disclosure integration

Hybrid v4 is only Layer 1 of 3:

```
Layer 1 (mem_search):     compact results, ~100 tokens each
                           hybrid v4 → top-10 → CompactResult[]

Layer 2 (mem_timeline):   session context around an observation
                           same session → all obs → chronological

Layer 3 (mem_get):        full content, no truncation
                           single obs → complete Observation
```

**Token budget guidance:**

```
Layer 1: 10 results × 100 tokens = ~1,000 tokens
         → Agent scans, identifies what to drill into

Layer 2: ~15 results × 200 tokens = ~3,000 tokens
         → Agent gets session context around key observation

Layer 3: 1 result × ~2,000 tokens (full content + verbatim)
         → Agent reads complete memory
```

Total per typical search session: 1,000 + 3,000 + 2,000 = ~6,000 tokens.
Well within most agent context windows.

---

## Eval: measuring hybrid v4 quality

### Expected R@5 progression

```
FTS5 alone:          ~70% R@5  (baseline)
Semantic alone:      ~80% R@5  (better for paraphrases)
Hybrid (FTS+Sem):    ~88% R@5  (complementary signals)
+ Temporal:          ~92% R@5  (session context helps)
+ Preferences:       ~93% R@5  (project patterns help)
+ Decay×Saliency:    ~94% R@5  (importance signal helps)
+ json2vec Phase 2:  ~97% R@5  (attributed embeddings)
+ Cross-encoder:     ~99% R@5  (v0.4 reranking)
```

### Running the eval

```bash
# Requires >= 20 observations to be meaningful
npm run eval my-project

# Compare strategies:
# - fts5_only
# - semantic_only  
# - hybrid_v4 (all 5 signals)
```

---

## Pending hybrid v4 tasks

| # | Task | Priority | Done |
|---|---|---|---|
| HV4-01 | Measure actual R@5 baseline (fts5_only) | 🟠 | ⬜ |
| HV4-02 | Measure R@5 for hybrid_v4 | 🟠 | ⬜ |
| HV4-03 | Tune weights based on eval results | 🟡 | ⬜ |
| HV4-04 | Query embedding cache (OPT-01) | 🟠 | ⬜ |
| HV4-05 | embedQueryAtLevel() for palace routing (v0.4) | 🟢 | ⬜ |
| HV4-06 | Graph signal (Signal 6, v0.4) | 🟢 | ⬜ |
| HV4-07 | K constant tuning (currently 60) | 🟢 | ⬜ |
| HV4-08 | FTS5 column weights (title=3x, content=2x) | 🟡 | ⬜ |
| HV4-09 | Configurable weights via env vars | 🟢 | ⬜ |
| HV4-10 | eval-compare CLI command | 🟡 | ⬜ |
