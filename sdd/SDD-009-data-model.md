# SDD-009 — Data Model & Schema Evolution

**Scope:** All versions  
**Theme:** How data is structured, stored, and migrated across versions  
**Status:** 🔄 v0.1 complete, v0.2 fields added

---

## Core data model

### Observation — the primary unit

```
┌─────────────────────────────────────────────────────────────┐
│ Observation                                                 │
│                                                             │
│ Identity                   │ Decay (Ebbinghaus)             │
│  id           TEXT PK      │  strength       REAL 0.0-1.0  │
│  title        TEXT         │  access_count   INT            │
│  type         TEXT ENUM    │  last_accessed  INT (ms)       │
│  scope        TEXT ENUM    │  archived_at    INT NULL       │
│  project      TEXT (wing)  │                               │
│  room         TEXT NULL    │ Saliency (v0.2)               │
│  topic_key    TEXT NULL    │  saliency           REAL       │
│  session_id   TEXT FK      │  pinned             BOOL       │
│  agent        TEXT NULL    │  relation_degree    INT        │
│  privacy      TEXT ENUM    │  contradiction_count INT       │
│  created_at   INT (ms)     │  project_centrality REAL       │
│  updated_at   INT (ms)     │                               │
│                            │ Semantic dedup (v0.2)          │
│ Content                    │  evidence_count     INT        │
│  content      TEXT         │  merged_from        TEXT NULL  │
│  verbatim     TEXT NULL    │                               │
│  prompt_ctx   TEXT NULL    │ Hygiene                       │
│  content_hash TEXT         │  duplicate_count    INT        │
│                            │  revision_count     INT        │
│                            │  last_seen_at       INT NULL   │
│                            │  deleted_at         INT NULL   │
└─────────────────────────────────────────────────────────────┘
```

### Session — lifecycle tracking

```
┌─────────────────────────────────────────────────────────────┐
│ Session                                                     │
│  id           TEXT PK                                       │
│  project      TEXT                                          │
│  agent        TEXT NULL                                     │
│  summary      TEXT NULL                                     │
│  goal         TEXT NULL                                     │
│  discoveries  TEXT NULL                                     │
│  accomplished TEXT NULL                                     │
│  next_steps   TEXT NULL                                     │
│  files        TEXT NULL     ← comma-separated paths         │
│  started_at   INT (ms)                                      │
│  ended_at     INT NULL (ms)                                 │
└─────────────────────────────────────────────────────────────┘
```

### Relation — knowledge graph edges

```
┌─────────────────────────────────────────────────────────────┐
│ Relation                                                    │
│  source_id  TEXT FK → observations.id                       │
│  target_id  TEXT FK → observations.id                       │
│  type       TEXT ENUM (supersedes|contradicts|extends|      │
│                         related|caused_by)                  │
│  strength   REAL 0.0-1.0  ← also decays over time          │
│  evidence   TEXT           ← why this relation exists       │
│  created_at INT (ms)                                        │
│  PRIMARY KEY (source_id, target_id, type)                   │
└─────────────────────────────────────────────────────────────┘
```

### Belief — stable conclusions (v0.2 schema, v0.3 logic)

```
┌─────────────────────────────────────────────────────────────┐
│ Belief                                                      │
│  id               TEXT PK                                   │
│  project          TEXT                                      │
│  statement        TEXT     ← "We use RS256 for JWT signing" │
│  confidence       REAL 0-1                                  │
│  evidence_ids     TEXT      ← JSON array of obs_ids         │
│  contradicted_by  TEXT      ← JSON array of obs_ids         │
│  pinned           BOOL                                      │
│  created_at       INT (ms)                                  │
│  updated_at       INT (ms)                                  │
│  deleted_at       INT NULL                                  │
└─────────────────────────────────────────────────────────────┘
```

### Supporting tables

```
search_log          → preference patterns for hybrid v4 signal 4
sync_manifest       → node sync state (last_sync_at, checksum)
working_memory_log  → audit trail of flushed sessions (v0.2)
eval_datasets       → stored eval question sets
eval_results        → eval strategy comparison results
```

---

## Entity relationships

```
Session 1──* Observation (session_id FK)
Observation *──* Observation (via Relation)
Observation *──* Belief (via evidence_ids JSON array)
Observation 1──* search_log (project + created_at)
```

---

## Field semantics

### `type` field — ObsType

| Value | Use when | Saliency base | Decay stability |
|---|---|---|---|
| `architecture` | System design decisions | 0.90 | 90 days |
| `decision` | Team/project decisions | 0.80 | 60 days |
| `config` | Configuration, env vars | 0.75 | 180 days |
| `pattern` | Recurring patterns | 0.65 | 45 days |
| `bugfix` | Bug fixes, root causes | 0.55 | 30 days |
| `learning` | Things learned | 0.45 | 14 days |
| `discovery` | Unexpected findings | 0.35 | 21 days |

### `room` field — topic family

Derived from `topic_key`. Examples:
- `topic_key = "architecture/auth-jwt"` → `room = "architecture"`
- `topic_key = "bug/null-pointer-auth"` → `room = "bug"`
- `topic_key = null` → `room = null` (orphaned observation)

Room is a LowCardinality field — kept in a limited vocabulary per project.
New rooms are created by the agent via `mem_suggest_topic_key`.

### `privacy` field

| Value | Stored | Embedded | Synced to cloud |
|---|---|---|---|
| `public` | ✅ | ✅ | ✅ |
| `local` | ✅ | ✅ | ❌ |
| `session` | ✅ | ❌ | ❌ |
| `redacted` | `[REDACTED]` in all fields | ❌ | ❌ |

Tags stripped at 2 layers:
1. Before storage: `stripPrivate(content)` in `mem_save`
2. Before embedding: always, regardless of privacy level

### `strength` vs `saliency` (v0.2)

```
strength  = "how well is this retained?" (Ebbinghaus forgetting curve)
            Starts at 1.0. Decays over time. Reinforced on access.
            Formula: exp(-days_since_access / stability)
            stability = log(access_count + 1) × base_stability[type]

saliency  = "how important is this?" (cognitive relevance)
            Computed from 6 weighted signals (see SDD-004).
            Updated when graph changes (new relations).
            Pinned observations: saliency = 1.0 always.

Archiving: requires BOTH strength < threshold AND saliency < 0.3
           Pinned observations are NEVER archived.
```

### `evidence_count` (v0.2)

Number of distinct observations merged into this memory via semantic dedup.
Starts at 1 (the original save). Incremented each time `action = "reinforce"`.

High `evidence_count` is a saliency signal — the concept was observed many times.

### `merged_from` (v0.2)

JSON array of `session_id` values from sessions that contributed to this memory.
Used for audit trail: "this memory was observed in 5 different sessions."

---

## Palace structure mapping

```
Observation field → Palace level → Vector index
─────────────────────────────────────────────────
project + type + scope + agent  → wing   → VEC_WING
room + topic_key + title        → room   → VEC_ROOM
content + verbatim              → drawer → VEC_DRAWER
all fields concatenated         → root   → VEC_ROOT
```

Each vector index has the same number of dimensions (default: 768).
Indexes are independent — a query on `drawer` doesn't pollute `wing` results.

---

## Schema per backend

### SQLite / D1 (001_init.sql)

- FTS5 virtual table with triggers (title, content, verbatim, topic_key, type, room)
- `pinned` stored as INTEGER 0/1 (SQLite has no BOOLEAN)
- `archived_at`, `deleted_at` stored as INTEGER NULL (0 means not set in CH)
- `archivable_observations` VIEW enforces both decay AND saliency gate

### PostgreSQL (001_init_pg.sql)

- Generated `search_vec tsvector` column for FTS (index with GIN)
- `pinned` is native BOOLEAN
- `evidence_ids`, `contradicted_by` in Beliefs table are JSONB
- pg_trgm extension for fuzzy text search
- All timestamps as BIGINT (Unix ms)

### ClickHouse (001_init_ch.sql)

- `ReplacingMergeTree(updated_at)` — upserts via INSERT + background merge
- `FINAL` keyword required on all SELECT queries to get deduplicated rows
- `pinned` stored as UInt8 (0/1)
- FTS via `tokenbf_v1` bloom filter (fast keyword pre-filter)
- Vector search via `usearch` HNSW index (built-in, no extension needed)
- `LowCardinality(String)` for enum-like fields (project, type, scope, agent)
- `weak_observations` materialized view pre-computes decay candidates

### ScyllaDB (001_init_scylla.cql)

- Only write-path tables: `decay_state`, `decay_counters`, `search_log`, `session_state`, `preference_counters`, `sync_cursors`
- `decay_counters` uses Cassandra COUNTER type (lock-free atomic increment)
- `search_log` uses TimeWindowCompactionStrategy + TTL 90 days
- Partition key design: always include project for data locality

---

## Schema evolution rules

### Rule 1: Never drop columns without a migration period

```
v0.X: ADD COLUMN new_field (with default)
v0.X+1: backfill new_field for existing rows
v0.X+2: mark old_field as deprecated in SDD
v0.X+3: DROP COLUMN old_field (breaking change, major version bump)
```

### Rule 2: Migrations must be idempotent

All migration files use `IF NOT EXISTS` and `IF NOT EXISTS` patterns.
Running a migration twice must produce the same result.

```sql
-- Good:
ALTER TABLE observations ADD COLUMN IF NOT EXISTS saliency REAL NOT NULL DEFAULT 0.5;
CREATE INDEX IF NOT EXISTS idx_saliency ON observations(saliency);

-- Bad:
ALTER TABLE observations ADD COLUMN saliency REAL;  -- fails if run twice
```

### Rule 3: Migration ordering

```
001_init.sql          → base schema (all versions)
002_tei_udf.sql       → feature addon (CH only, optional)
003_v0.2.sql          → upgrade from v0.1 (safe ADD COLUMN only)
004_v0.3.sql          → future (beliefs logic, episode cache)
```

### Rule 4: Backfill strategy for new fields

When a new saliency field is added with `DEFAULT 0.5`, existing observations
have an approximation. The enrichment pipeline (v0.5) will backfill correct values.
Until then, the default is acceptable — the system degrades gracefully.

---

## Migration guide: v0.1 → v0.2

### What changes

New columns in `observations`:
- `saliency REAL DEFAULT 0.5`
- `pinned INTEGER DEFAULT 0`
- `relation_degree INTEGER DEFAULT 0`
- `contradiction_count INTEGER DEFAULT 0`
- `project_centrality REAL DEFAULT 0.0`
- `evidence_count INTEGER DEFAULT 1`
- `merged_from TEXT NULL`

New tables: `beliefs`, `working_memory_log`
New view: `archivable_observations` (replaces simple strength threshold)
New indexes: `idx_saliency`, `idx_pinned`, `idx_evidence_count`

### Run migration

```bash
# SQLite (local)
sqlite3 ~/.ginapse/ginapse.db < migrations/003_v0.2.sql

# D1 (Cloudflare)
wrangler d1 execute ginapse --file migrations/003_v0.2.sql
# Production:
wrangler d1 execute ginapse --file migrations/003_v0.2.sql --remote

# PostgreSQL (self-hosted)
psql $DATABASE_URL < migrations/003_v0.2.sql

# ClickHouse (self-hosted)
# ClickHouse uses ALTER TABLE — handled in 001_init_ch.sql already
# For existing CH installations, run manually:
docker exec ginapse-clickhouse clickhouse-client \
  -u ginapse --password $PW \
  --query "ALTER TABLE observations ADD COLUMN IF NOT EXISTS saliency Float32 DEFAULT 0.5"
# (repeat for each new column)
```

### Post-migration: saliency backfill

After migration, all existing observations have `saliency = 0.5` (default).
The enrichment pipeline will compute correct values. To accelerate:

```bash
# Manually trigger saliency refresh for a project
npx ginapse-cf refresh-saliency my-project

# Or for all projects (takes time with many observations)
npx ginapse-cf refresh-saliency --all
```

**Note:** `refresh-saliency` CLI command is not yet implemented — tracked in SDD-001 TASK-001.

---

## Data lifecycle

```
Agent calls mem_save()
    │
    ├─► Observation created (strength=1.0, saliency=TYPE_SALIENCY[type])
    │
    ├─► [async] Embedding generated → vectors inserted
    │
    ├─► [async] Relations detected → relation_degree updated
    │
    ├─► [async] Saliency refreshed with new relation_degree
    │
    │   ... time passes ...
    │
    ├─► Agent calls mem_search() → observation reinforced
    │     strength += 0.05, access_count++, last_accessed = now
    │
    │   ... more time passes without access ...
    │
    ├─► Decay job runs (daily cron)
    │     strength = exp(-days / stability)
    │     IF strength < threshold AND saliency < 0.3 AND NOT pinned:
    │       archived_at = now  (soft archive, not deleted)
    │
    ├─► Archived observation: excluded from mem_search results
    │     Still retrievable via mem_get_observation(id)
    │
    └─► [optional] Agent calls mem_delete(id, hard=true)
          Hard delete: removed from store AND vector indexes
```

---

## Soft delete vs archive vs hard delete

| State | `deleted_at` | `archived_at` | Appears in search | Retrievable |
|---|---|---|---|---|
| Active | NULL | NULL | ✅ | ✅ |
| Archived | NULL | set | ❌ | ✅ via mem_get |
| Soft deleted | set | — | ❌ | ❌ |
| Hard deleted | — | — | ❌ | ❌ (gone) |

Archived vs soft-deleted distinction:
- **Archive**: Ebbinghaus decay + low saliency. The memory faded naturally.
  Still exists, can be retrieved explicitly. May come back if saliency increases.
- **Soft delete**: Agent explicitly removed it (mem_delete). Logically deleted.
  Kept for audit trail. Not recoverable via normal tools.
- **Hard delete**: No trace. Used for GDPR compliance or storage cleanup.

---

## Vector index consistency

Vector indexes (VEC_WING, VEC_ROOM, VEC_DRAWER, VEC_ROOT) are:
- **Eventually consistent** with the observations table
- Populated **asynchronously** after `mem_save`
- Can be **rehydrated** from observations if corrupted

### Rehydration procedure

```bash
# If vector indexes are out of sync with observations:
npx ginapse-cf rehydrate-vectors [--project my-project]

# Algorithm:
# 1. Get all observations from store (deleted_at IS NULL)
# 2. For each: embed → insert into vector stores
# 3. Delete vector entries for deleted/archived obs
```

### Known consistency gap

Between `mem_save` return and embedding completion (~50-200ms),
`mem_search` will not find the new observation via semantic signal.
FTS5 finds it immediately (sync insert).

This is by design — semantic search is eventual, keyword search is immediate.

---

## Storage size estimates

Per 1,000 observations:

| Backend | Observations | Vectors (4 levels × 768 dims) | Total |
|---|---|---|---|
| SQLite | ~2 MB | ~12 MB (LanceDB) | ~14 MB |
| D1 | ~2 MB | ~12 MB (Vectorize) | ~14 MB |
| ClickHouse | ~0.5 MB (columnar) | ~4 MB (compressed HNSW) | ~4.5 MB |
| PostgreSQL | ~3 MB | ~12 MB (pgvector) | ~15 MB |

**Practical limits:**

| Backend | Soft limit | Hard limit | Notes |
|---|---|---|---|
| SQLite | 100k obs | No limit | Performance degrades at ~500k |
| D1 | 10GB | 10GB | CF D1 free tier limit |
| Vectorize (free) | ~6,500 obs | 5M dims | 4 vectors × 768 = 3072 dims/obs |
| Vectorize (paid) | much higher | — | Consult CF pricing |
| ClickHouse | 100M obs | No limit | Depends on disk |
| ScyllaDB | No practical limit | — | Horizontal scaling |

---

## Pending schema tasks

| # | Task | Version | Priority |
|---|---|---|---|
| SCH-001 | Add `superseded_by` to observations (belief reference) | v0.3 | MEDIUM |
| SCH-002 | Add `episode_id` to sessions | v0.3 | MEDIUM |
| SCH-003 | Add `room_embeddings` cache table | v0.5 | LOW |
| SCH-004 | Add `enrichment_queue` table | v0.5 | LOW |
| SCH-005 | Add `topology_cache` table | v0.5 | LOW |
| SCH-006 | Add `caused_by_files` to relations (for auto-detection) | v0.4 | LOW |
| SCH-007 | Backfill `project_centrality` for existing obs | v0.2 | HIGH |
| SCH-008 | PostgreSQL migration: add v0.2 fields | v0.2 | HIGH |
| SCH-009 | ClickHouse: add `beliefs` and `working_memory_log` tables | v0.2 | MEDIUM |
