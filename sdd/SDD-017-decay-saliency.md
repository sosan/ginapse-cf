# SDD-017 — Decay & Saliency Calibration

**Scope:** v0.2+  
**Theme:** How to tune Ebbinghaus decay and saliency signals for your use case  
**Status:** ⚠️ Defaults defined — calibration guide needed, no tooling yet

---

## Two orthogonal systems

```
DECAY (Ebbinghaus)          SALIENCY (importance)
────────────────────        ──────────────────────
"Will I forget this?"       "Does this matter?"
Time-dependent              Structure-dependent
Resets on access            Updates on graph changes
0.0 = forgotten             0.0 = irrelevant
1.0 = fresh                 1.0 = critical
Per ObsType stability       6-signal weighted score
```

**Key insight:** A memory can score low on BOTH, either, or BOTH HIGH.
Only archiving requires low on BOTH simultaneously.

```
High decay + Low saliency  → Recent but trivial → archive soon
Low decay  + High saliency → Old but critical   → never archive
High decay + High saliency → Fresh and critical  → keep indefinitely
Low decay  + Low saliency  → Old and trivial    → archive now
```

---

## Decay system

### The Ebbinghaus forgetting curve

```
strength(t) = exp( -t / stability )

where:
  t          = days since last access
  stability  = log(access_count + 1) × base_stability[type]
```

### Base stability by ObsType

```typescript
export const DECAY_PROFILES: Record<ObsType, DecayConfig> = {
  architecture: { base_stability: 90,  access_multiplier: 2.0, archive_threshold: 0.10 },
  decision:     { base_stability: 60,  access_multiplier: 1.8, archive_threshold: 0.10 },
  config:       { base_stability: 180, access_multiplier: 1.0, archive_threshold: 0.05 },
  pattern:      { base_stability: 45,  access_multiplier: 1.6, archive_threshold: 0.10 },
  bugfix:       { base_stability: 30,  access_multiplier: 1.2, archive_threshold: 0.20 },
  learning:     { base_stability: 14,  access_multiplier: 1.5, archive_threshold: 0.15 },
  discovery:    { base_stability: 21,  access_multiplier: 1.3, archive_threshold: 0.20 },
};
```

### How stability accumulates

```
access_count  stability multiplier (architecture, base=90)
─────────────────────────────────────────────────────────
0 accesses    log(1) × 90 = 0     days  ← unstable (never accessed)
1 access      log(2) × 90 = 62    days
2 accesses    log(3) × 90 = 99    days
5 accesses    log(6) × 90 = 161   days
10 accesses   log(11) × 90 = 209  days
20 accesses   log(21) × 90 = 271  days
```

**Real example:**
```
Architecture decision, accessed 3 times:
  stability = log(4) × 90 = 125 days
  
  Day 0:   strength = 1.0  (saved)
  Day 30:  strength = 0.79
  Day 60:  strength = 0.62
  Day 90:  strength = 0.49
  Day 125: strength = 0.37
  Day 180: strength = 0.24
  Day 250: strength = 0.14  ← approaching archive_threshold (0.10)

But if accessed again on Day 90:
  access_count → 4
  new stability = log(5) × 90 = 145 days
  strength resets: exp(-0/145) = 1.0 at next access
```

### Configuring decay for your use case

**Project with long-lived architecture (e.g. stable product):**
```typescript
// Increase base_stability for architecture
DECAY_PROFILES["architecture"].base_stability = 180;  // 6 months vs 3 months

// Decrease archive_threshold (harder to archive)
DECAY_PROFILES["architecture"].archive_threshold = 0.05;  // 5% vs 10%
```

**Fast-moving project (e.g. startup pivoting often):**
```typescript
// Decrease stability — things change fast
DECAY_PROFILES["decision"].base_stability = 30;  // 1 month vs 2 months
DECAY_PROFILES["architecture"].base_stability = 45;  // 6 weeks vs 3 months
```

**Research project (learnings are permanent):**
```typescript
// High stability for learning type
DECAY_PROFILES["learning"].base_stability = 90;   // 3 months vs 2 weeks
DECAY_PROFILES["discovery"].base_stability = 60;  // 2 months vs 3 weeks
```

### Future: environment-based configuration

```bash
# Planned: override decay profiles via env vars
DECAY_ARCHITECTURE_STABILITY=180
DECAY_ARCHITECTURE_THRESHOLD=0.05
DECAY_BUGFIX_STABILITY=30
```

---

## Saliency system

### The 6-signal formula

```
saliency = Σ (signal × weight)
         = type_weight × 0.30
         + relation_degree_norm × 0.25
         + project_centrality × 0.20
         + revision_count_norm × 0.12
         + evidence_count_norm × 0.08
         + contradiction_count_norm × 0.05
```

### Signal explanations

#### type_weight (30% of saliency)

The base importance of the observation type:

```typescript
export const TYPE_SALIENCY: Record<ObsType, number> = {
  architecture: 0.90,  // most important — defines the system
  decision:     0.80,  // team decisions
  config:       0.75,  // configuration is permanent
  pattern:      0.65,  // reusable knowledge
  bugfix:       0.55,  // root causes matter
  learning:     0.45,  // useful but less structural
  discovery:    0.35,  // exploratory — often superseded
};
```

**Why config is high (0.75)?**
Config observations often contain environment setup, credential locations,
deployment parameters — permanently relevant even if rarely accessed.

**Why discovery is low (0.35)?**
Discoveries are exploratory. They often get superseded by decisions or
architecture observations that formalize the discovery.

#### relation_degree (25% of saliency)

Number of graph edges (relations to other observations).

```
Normalization: min(relation_degree, 20) / 20

Examples:
  0 relations:  0.00  → orphaned observation, low importance
  3 relations:  0.15  → mildly connected
  10 relations: 0.50  → moderately central
  20+ relations: 1.00  → hub of the knowledge graph
```

**Why this matters:** Observations that are referenced by many others are
definitionally central to the project's knowledge. If 10 other observations
point to "JWT auth decision", that decision is clearly important.

#### project_centrality (20% of saliency)

How central the observation's `room` (topic family) is to the project.
Computed via PageRank on the room-level graph (v0.5).

**Current state (v0.2):** Always 0.0 — not yet computed.
Will be populated by the enrichment pipeline in v0.5.

**When active:**
```
"architecture" room has many observations and many cross-links
  → project_centrality = 0.85 for all obs in that room

"config/deploy-script" room has 1 observation and no links
  → project_centrality = 0.12 for that observation
```

#### revision_count (12% of saliency)

How many times the observation has been updated (via upsert/topic_key).

```
Normalization: min(revision_count, 10) / 10

Examples:
  0 revisions: 0.00  → never updated
  2 revisions: 0.20  → evolved twice
  5 revisions: 0.50  → actively maintained
  10+ revisions: 1.00 → frequently revised = important living document
```

**Example:** "Auth architecture" updated 8 times over 6 months.
revision_count=8 → score=0.80 → high saliency contribution.

#### evidence_count (8% of saliency)

How many observations were merged into this one via semantic dedup (v0.2).

```
Normalization: min(evidence_count - 1, 10) / 10  (subtract 1: base is 1)

Examples:
  1 (original):    0.00  → never reinforced
  3 (merged 2):    0.20  → seen in 2 other sessions
  6 (merged 5):    0.50  → frequently recurring insight
  11+ (merged 10): 1.00  → this insight appears constantly
```

**Example:** "JWT uses RS256" was reinforced 7 times across 7 sessions.
evidence_count=8 → score=0.70 → high saliency contribution (seen everywhere).

#### contradiction_count (5% of saliency)

How many times this observation has been contradicted by newer observations.

```
Normalization: min(contradiction_count, 5) / 5

Examples:
  0 contradictions: 0.00  → not contested (not necessarily unimportant)
  1 contradiction:  0.20  → someone disagreed
  3 contradictions: 0.60  → actively contested
  5+ contradictions: 1.00 → controversial
```

**Why contested = important?**
If multiple agents are contradicting a memory, they keep referencing it.
That attention indicates the memory is relevant to ongoing work.

---

## Calibrating saliency weights

### When to increase type_weight influence (>30%)

Your project has very heterogeneous observation types where type alone
is a strong predictor of importance.

```typescript
const weights = {
  type_weight:         0.45,  // ↑ up from 0.30
  relation_degree:     0.20,  // ↓
  project_centrality:  0.15,  // ↓
  revision_count:      0.10,
  evidence_count:      0.07,
  contradiction_count: 0.03,
};
```

### When to increase relation_degree influence (>25%)

Your project has a well-developed knowledge graph with many relations.
High-connectivity observations should rank highest.

```typescript
const weights = {
  type_weight:         0.20,  // ↓
  relation_degree:     0.40,  // ↑
  project_centrality:  0.20,
  revision_count:      0.10,
  evidence_count:      0.07,
  contradiction_count: 0.03,
};
```

### When to increase revision_count influence (>12%)

Long-running projects where actively maintained knowledge is most valuable.

```typescript
const weights = {
  type_weight:         0.25,
  relation_degree:     0.20,
  project_centrality:  0.15,
  revision_count:      0.25,  // ↑
  evidence_count:      0.12,
  contradiction_count: 0.03,
};
```

---

## Saliency score examples

### Full calculation: architecture decision, 6 months old

```
type_weight:         0.90 × 0.30 = 0.270
relation_degree:     15 relations → (15/20) × 0.25 = 0.188
project_centrality:  0.00 × 0.20 = 0.000  (not computed yet)
revision_count:      4 revisions → (4/10) × 0.12 = 0.048
evidence_count:      3 merged → (2/10) × 0.08 = 0.016
contradiction_count: 1 → (1/5) × 0.05 = 0.010

Total saliency = 0.532

decay (6mo, 3 accesses):
  stability = log(4) × 90 = 125 days
  strength  = exp(-180/125) = 0.237

Archive check: strength(0.237) < threshold(0.10)? NO → keep
               saliency(0.532) < 0.3? NO → keep
→ SAFE: not archived despite being 6 months old and rarely accessed
```

### Full calculation: old discovery, no connections

```
type_weight:         0.35 × 0.30 = 0.105
relation_degree:     0 relations → 0.00 × 0.25 = 0.000
project_centrality:  0.00 × 0.20 = 0.000
revision_count:      0 → 0.00 × 0.12 = 0.000
evidence_count:      1 → 0.00 × 0.08 = 0.000
contradiction_count: 0 → 0.00 × 0.05 = 0.000

Total saliency = 0.105

decay (3 months, 0 accesses):
  stability = log(1) × 21 = 0 → exp(-90/0) = 0.0 (effectively 0)

Archive check: strength(0.0) < threshold(0.20)? YES
               saliency(0.105) < 0.3? YES
               pinned? NO
→ ARCHIVED
```

---

## Archive threshold tuning

Current thresholds:

```
decay threshold:    varies by ObsType (0.05 - 0.20)
saliency threshold: fixed at 0.3 (universal)
```

### When to lower the saliency threshold (< 0.3)

More aggressive archiving — only truly central observations survive.
Good for projects with many low-quality observations polluting search.

```typescript
// In runDecayJob():
if (saliencyEngine.shouldArchive(obs, profile.archive_threshold, 0.15)) {
  // archive_saliency_threshold lowered from 0.3 to 0.15
}
```

### When to raise the saliency threshold (> 0.3)

More conservative archiving — keep more observations longer.
Good for research projects where every observation has value.

```typescript
if (saliencyEngine.shouldArchive(obs, profile.archive_threshold, 0.45)) {
  // archive_saliency_threshold raised from 0.3 to 0.45
}
```

### Future: environment-based threshold config

```bash
# Planned: override thresholds via env vars
SALIENCY_ARCHIVE_THRESHOLD=0.3     # global saliency threshold
DECAY_SALIENCY_THRESHOLD=0.3       # alias
```

---

## Decay job behavior

### When it runs

```
Local:          npx ginapse-cf decay  (manual)
                or cron: "0 3 * * *" (3am daily via system cron)
CF Workers:     wrangler cron: "0 3 * * *" → scheduled() handler
Docker:         Add cron container or use CF Workers scheduled
```

### What it does

```typescript
async runDecayJob(): Promise<DecayJobResult> {
  // 1. Get all observations with strength < 0.5 (candidates)
  const weak = await store.getWeak(0.5);

  for (const obs of weak) {
    // 2. Recompute strength using Ebbinghaus formula
    const profile     = DECAY_PROFILES[obs.type];
    const daysSince   = (Date.now() - obs.last_accessed) / 86_400_000;
    const stability   = Math.log(obs.access_count + 1) * profile.base_stability;
    const newStrength = Math.exp(-daysSince / Math.max(stability, 1));

    // 3. Update strength in store
    await store.updateDecay(obs.id, newStrength, obs.access_count, obs.last_accessed);

    // 4. Archive if both thresholds crossed AND not pinned
    if (saliencyEngine.shouldArchive(obs, profile.archive_threshold)) {
      await store.archive(obs.id);
      archived++;
    } else if (obs.pinned || obs.saliency > 0.3) {
      skipped++;  // protected by saliency/pinning
    }
  }

  return { updated, archived, skipped };
}
```

### Decay job output

```bash
npm run decay

[decay] Processed 1247 observations
[decay] Updated strength: 342
[decay] Archived: 18 (strength < threshold AND saliency < 0.3)
[decay] Skipped: 24 (high saliency or pinned protected them)

Archived:
  obs-abc123  "Explored GraphQL schema options"  type=discovery  strength=0.03  saliency=0.18
  obs-xyz456  "Tried Redis as primary DB"        type=decision   strength=0.05  saliency=0.22
  ...

Skipped (protected by saliency):
  obs-def789  "Auth architecture v1"  type=architecture  strength=0.08  saliency=0.72  ← kept
  obs-ghi012  "Core config"           type=config        strength=0.04  saliency=0.68  ← kept
```

---

## Diagnostic queries

### Find memories at risk of archiving

```sql
-- SQLite: observations approaching archive threshold
SELECT id, title, type, strength, saliency, pinned,
       round((julianday('now') - julianday(datetime(last_accessed/1000, 'unixepoch'))), 1) as days_since_access
FROM observations
WHERE deleted_at IS NULL AND archived_at IS NULL AND pinned = 0
  AND strength < 0.3
  AND saliency < 0.5
ORDER BY strength ASC, saliency ASC
LIMIT 20;
```

```sql
-- ClickHouse: same query
SELECT id, title, type, strength, saliency, pinned,
       (now() - fromUnixTimestamp64Milli(last_accessed)) / 86400 AS days_since_access
FROM observations FINAL
WHERE deleted_at = 0 AND archived_at = 0 AND pinned = 0
  AND strength < 0.3 AND saliency < 0.5
ORDER BY strength ASC, saliency ASC
LIMIT 20;
```

### Find highly salient but weakly retained memories

```sql
-- These are candidates for mem_pin
SELECT id, title, type, strength, saliency
FROM observations
WHERE deleted_at IS NULL AND archived_at IS NULL AND pinned = 0
  AND strength < 0.3    -- old/rarely accessed
  AND saliency > 0.6    -- but highly salient
ORDER BY saliency DESC;
```

### Find orphaned observations (no relations)

```sql
SELECT o.id, o.title, o.type, o.saliency, o.created_at
FROM observations o
LEFT JOIN relations r ON o.id = r.source_id OR o.id = r.target_id
WHERE o.deleted_at IS NULL AND r.source_id IS NULL
ORDER BY o.created_at DESC;
```

---

## Pending calibration tasks

| # | Task | Priority | Done |
|---|---|---|---|
| CAL-01 | Run decay job on real project, measure archived/skipped ratio | 🟠 | ⬜ |
| CAL-02 | Measure saliency distribution across observation types | 🟠 | ⬜ |
| CAL-03 | Identify optimal saliency archive threshold empirically | 🟡 | ⬜ |
| CAL-04 | Add DECAY_* env vars for runtime configuration | 🟡 | ⬜ |
| CAL-05 | Add SALIENCY_* env vars for runtime configuration | 🟡 | ⬜ |
| CAL-06 | Decay diagnostic CLI command (`npm run decay-report`) | 🟡 | ⬜ |
| CAL-07 | Saliency diagnostic query in mem_doctor output | 🟡 | ⬜ |
| CAL-08 | Compute project_centrality (currently always 0.0) | 🔴 | ⬜ |
| CAL-09 | Relation decay (relations also decay over time) | 🟢 | ⬜ |
| CAL-10 | Plot decay curves in eval report | 🟢 | ⬜ |
