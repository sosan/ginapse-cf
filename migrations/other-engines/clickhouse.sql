-- ─────────────────────────────────────────────────────────────────
-- Ginapse schema — ClickHouse (self-hosted / VPS)
-- Unifies IStore + IVectorStore in a single system
--
-- Requirements:
--   ClickHouse >= 24.8 for the base schema.
--   ClickHouse >= 25.8 (LTS) if you enable the optional vector_similarity
--   ANN index on the vectors_* tables (see commented INDEX lines below).
--   Verified against 24.10.2.80, 25.8.33.6 and chDB 26.11:
--     - usearch(...) index type was REMOVED in 25.x — do not use it.
--     - vector_similarity('hnsw','cosineDistance',<dims>) is GA in 25.8.
--   The database must use the Atomic engine (default) for CREATE OR REPLACE
--   VIEW to work.
--
-- Run (multi-statement, clickhouse-client only: the HTTP interface accepts
-- ONE statement per request). The runner MUST stop at the first error —
-- section 0 aborts the whole file on purpose:
--   clickhouse-client --database ginapse --multiquery < migrations/other-engines/clickhouse.sql
--
-- IDEMPOTENT and safe to run on every start. Sections:
--   0. Guards    : abort BEFORE touching anything if an existing table has a
--                  structure that CREATE IF NOT EXISTS cannot fix (wrong
--                  ORDER BY, non-ReplacingMergeTree engine, version column
--                  that is not updated_at, legacy embedding_queue key, old
--                  MATERIALIZED VIEW weak_observations on CH < 26).
--   1. Tables    : CREATE IF NOT EXISTS (fresh install).
--   2. Catch-up  : ADD COLUMN/INDEX IF NOT EXISTS + CHECK repair (DROP+ADD)
--                  for deployments created by an older version.
--   3. Version   : force DEFAULT 0 on updated_at (undoes an old DEFAULT now()).
--   4. Views.
--
-- Legacy embedding_queue (key (status, obs_id, level)): NOT migrated here —
-- copying+EXCHANGE on every start loses rows written between copy and swap.
-- Stop the embedding workers and run clickhouse_queue_migrate.sql ONCE, then
-- re-run this file (section 0 tells you if you forgot).
--
-- Notes:
--   - ReplacingMergeTree dedups on the FULL ORDER BY key. observations is
--     ORDER BY (project, id), so upserts by id really replace. ClickHouse
--     has no UNIQUE constraint: the (topic_key, project, scope) upsert is
--     enforced by the application (find-then-update), not the engine.
--   - WRITE RULE for updated_at (ReplacingMergeTree version): only a CONTENT
--     change bumps it. State writes (strength/access_count/last_accessed/
--     archived_at) re-INSERT the row keeping the updated_at they read, ideally
--     server-side:
--       INSERT INTO observations SELECT * REPLACE (access_count + 1 AS access_count)
--       FROM observations FINAL WHERE project = ? AND id = ?
--     Imports and sync set it explicitly. A stale write that bumps updated_at
--     wins the merge and silently overwrites a newer concurrent edit (lost
--     update, verified on chDB 26.11). With DEFAULT now() an insert that merely
--     OMITS updated_at does the same, hence DEFAULT 0 (section 3). Trade-off:
--     with DEFAULT 0 a content edit that forgets updated_at is silently
--     ignored, so the app must always set it on content changes.
--     The Go adapter implements this (updateState).
-- ─────────────────────────────────────────────────────────────────

-- ── 0. Guards ─────────────────────────────────────────────────────
-- Each guard throws only if an offending table EXISTS. On a fresh install
-- system.tables has no rows for them, so nothing happens.
--
-- NOTE: throwIf() requires a CONSTANT message (Code 44 otherwise, verified on
-- chDB 26.11 — it fails at analysis time even with zero offenders). Guards
-- 0a/0b build a dynamic message, so they use the if()+toUInt8(concat(...))
-- pattern instead: returns 0 when clean, and when offenders exist toUInt8
-- fails (Code 6) printing the offending names in the error. 0c/0d have
-- constant messages and keep throwIf.

-- 0a. Engine + version column: the version column cannot be altered in place.
SELECT if(count() > 0,
  toUInt8(concat('GUARD 0a - tables not ReplacingMergeTree(updated_at): ',
                 arrayStringConcat(groupArray(name), ', '),
                 '. Rebuild them (CREATE new, INSERT SELECT FINAL, EXCHANGE TABLES) before applying this schema.')),
  0)
FROM system.tables
WHERE database = currentDatabase()
  AND name IN ('observations', 'sessions', 'relations', 'beliefs',
               'vectors_root', 'vectors_wing', 'vectors_room', 'vectors_drawer',
               'embedding_queue')
  AND (engine != 'ReplacingMergeTree' OR engine_full NOT LIKE '%ReplacingMergeTree(updated_at)%');
-- sync_manifest is intentionally ReplacingMergeTree(last_sync_at): excluded.

-- 0b. ORDER BY keys that CREATE IF NOT EXISTS cannot fix.
SELECT if(count() > 0,
  toUInt8(concat('GUARD 0b - wrong ORDER BY: ',
                 arrayStringConcat(groupArray(concat(name, ' -> ', sorting_key)), ', '),
                 '. Expected: observations/sessions/beliefs (project, id), relations (source_id, target_id, type), vectors_* (obs_id). Rebuild before applying.')),
  0)
FROM system.tables
WHERE database = currentDatabase()
  AND ((name IN ('observations', 'sessions', 'beliefs') AND sorting_key != 'project, id')
    OR (name = 'relations' AND sorting_key != 'source_id, target_id, type')
    OR (name LIKE 'vectors_%' AND sorting_key != 'obs_id'));

-- 0c. Legacy embedding_queue key: migrate ONCE with the workers stopped.
SELECT throwIf(count() > 0,
  'embedding_queue has the legacy key (status, obs_id, level). Stop the embedding workers, run clickhouse_queue_migrate.sql once, then re-run this file.')
FROM system.tables
WHERE database = currentDatabase() AND name = 'embedding_queue' AND sorting_key != 'obs_id, level';

-- 0d. Old MATERIALIZED VIEW weak_observations: CREATE OR REPLACE VIEW replaces
-- it automatically on CH >= 26, but not on older versions.
SELECT throwIf(count() > 0 AND toUInt32(splitByChar('.', version())[1]) < 26,
  'weak_observations is a MATERIALIZED VIEW and this server is CH < 26: run DROP VIEW weak_observations first (CH >= 26 replaces it automatically).')
FROM system.tables
WHERE database = currentDatabase() AND name = 'weak_observations' AND engine = 'MaterializedView';

-- ── 1. Tables ─────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS observations
(
    id              String,
    title           String CODEC(ZSTD(3)),
    type            LowCardinality(String),
    content         String CODEC(ZSTD(3)),
    verbatim        String         DEFAULT '' CODEC(ZSTD(3)),
    topic_key       String         DEFAULT '',
    scope           LowCardinality(String)    DEFAULT 'project',
    project         LowCardinality(String),
    room            String         DEFAULT '',
    session_id      String,
    agent           LowCardinality(String)    DEFAULT '',
    prompt_context  String         DEFAULT '' CODEC(ZSTD(3)),
    privacy         LowCardinality(String)    DEFAULT 'public',
    content_hash    String,

    -- Decay state (Ebbinghaus)
    strength        Float32        DEFAULT 1.0,
    access_count    UInt32         DEFAULT 0,
    last_accessed   Int64          DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),
    archived_at     Int64          DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),   -- 0 = not archived

    -- Hygiene
    duplicate_count UInt32         DEFAULT 0,
    revision_count  UInt32         DEFAULT 0,
    last_seen_at    Int64          DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),
    deleted_at      Int64          DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),   -- 0 = not deleted

    created_at      Int64          CODEC(DoubleDelta, ZSTD(1)),
    updated_at      Int64          DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),

    -- Cognitive / consolidation columns (parity with Postgres schema)
    saliency        Float32        DEFAULT 0.5,
    pinned          UInt8          DEFAULT 0,
    relation_degree UInt32         DEFAULT 0,
    contradiction_count UInt32         DEFAULT 0,
    project_centrality Float32     DEFAULT 0,
    evidence_count  UInt32         DEFAULT 1,
    merged_from     String         DEFAULT '',
    superseded_by   String         DEFAULT '',

    CONSTRAINT chk_type    CHECK type IN ('bugfix','architecture','decision','pattern','config','discovery','learning','rationale'),
    CONSTRAINT chk_scope   CHECK scope IN ('project','personal'),
    CONSTRAINT chk_privacy CHECK privacy IN ('public','local','session','redacted'),

    -- ── Full-text search tokens (skip indexes, granule-level pre-filter) ──
    INDEX idx_title_fts   title     TYPE tokenbf_v1(8192, 3, 0)  GRANULARITY 4,
    INDEX idx_content_fts content   TYPE tokenbf_v1(16384, 3, 0) GRANULARITY 4,
    INDEX idx_topic_fts   topic_key TYPE tokenbf_v1(4096, 3, 0)  GRANULARITY 4,
    INDEX idx_title_ngram title     TYPE ngrambf_v1(4, 8192, 3, 0) GRANULARITY 4,

    -- ── Lookup skip indexes (columns NOT in ORDER BY) ──────────────
    -- idx_obs_id: relations stores only ids, so id-only lookups are a real
    -- path (measured on chDB 26.11: without it a point read scans ~150k rows;
    -- with it ~5k). id is in ORDER BY but AFTER project, so it cannot prune
    -- an id-only predicate.
    INDEX idx_created  created_at  TYPE minmax GRANULARITY 1,
    INDEX idx_obs_id   id          TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_obs_session session_id   TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_obs_hash  content_hash   TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_obs_topic topic_key      TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_obs_room  room           TYPE bloom_filter(0.01) GRANULARITY 1
)
ENGINE = ReplacingMergeTree(updated_at)
PRIMARY KEY (project, id)
ORDER BY (project, id)
-- index_granularity 1024, not 8192: with ~1.5KB content rows a granule of 8192
-- is ~12MB, so one point read pulled ~9.9MB (measured, 150k rows, chDB 26.11);
-- at 1024 it pulls ~0.8MB, at 256 ~0.46MB. 1024 keeps index memory sane.
-- NOTE: the created_at minmax index assumes time-ordered ids (UUIDv7/ULID).
-- With random UUIDv4 every granule spans the whole time range; the lower
-- granularity bounds the damage, and UUIDv7 would fix it properly.
SETTINGS index_granularity = 1024;

-- Vectors: one table per palace level. ReplacingMergeTree so re-embedding an
-- observation replaces its row instead of accumulating duplicates. Reads must
-- use FINAL (or LIMIT 1 BY obs_id ordered by updated_at DESC) and filter by
-- model: rows of different dimensions in one table make cosineDistance fail.
--
-- ANN index (optional, ClickHouse >= 25.8): add inside the table and set dims
-- to your embedder's output (768 for bge-base/TEI, 1024 for e5-large, 256 for
-- the Go hash embedder). Do NOT add GRANULARITY 1 — one index per part is the
-- recommended default. The index enforces the dims on INSERT.
--
--   INDEX ann_idx vector TYPE vector_similarity('hnsw', 'cosineDistance', 768)
--
-- Storage note: Float32 embeddings barely compress (~3KB/vector at 768
-- dims, not ~1KB); the HNSW index also lives in RAM. Consider index
-- quantization (bf16/i8) on a small VPS.

CREATE TABLE IF NOT EXISTS vectors_root
(
    obs_id       String,
    project      LowCardinality(String) DEFAULT '',
    content_hash String                 DEFAULT '',
    model        String                 DEFAULT '',
    vector       Array(Float32),
    updated_at   Int64                  DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),
    INDEX idx_project project TYPE bloom_filter(0.01) GRANULARITY 1
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY obs_id
SETTINGS index_granularity = 512;

-- The four levels are structurally identical: clone the root table.
CREATE TABLE IF NOT EXISTS vectors_wing   AS vectors_root;
CREATE TABLE IF NOT EXISTS vectors_room   AS vectors_root;
CREATE TABLE IF NOT EXISTS vectors_drawer AS vectors_root;

-- Sessions: ReplacingMergeTree version is updated_at (NOT started_at, which
-- never changes — otherwise last-insert wins arbitrarily).

CREATE TABLE IF NOT EXISTS sessions
(
    id           String,
    project      LowCardinality(String),
    agent        LowCardinality(String)  DEFAULT '',
    summary      String                  DEFAULT '' CODEC(ZSTD(3)),
    goal         String                  DEFAULT '' CODEC(ZSTD(3)),
    discoveries  String                  DEFAULT '' CODEC(ZSTD(3)),
    accomplished String                  DEFAULT '' CODEC(ZSTD(3)),
    next_steps   String                  DEFAULT '' CODEC(ZSTD(3)),
    files        String                  DEFAULT '' CODEC(ZSTD(3)),
    started_at   Int64                   CODEC(DoubleDelta, ZSTD(1)),
    ended_at     Int64                   DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),
    last_activity Int64                  DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),
    beliefs_formed String                DEFAULT '[]',
    episode_id   String                  DEFAULT '',
    updated_at   Int64                   DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),

    -- Per-project timeline by started_at (PG has idx_sessions_project_time;
    -- ORDER BY (project, id) prunes by project but not by time).
    INDEX idx_sess_started started_at TYPE minmax GRANULARITY 1
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (project, id);

-- Relations: no FK/cascade in ClickHouse, so deleting an observation must clean
-- its relations and vectors from the application. source_id is already the
-- prefix of ORDER BY, hence no bloom on it.

CREATE TABLE IF NOT EXISTS relations
(
    source_id   String,
    target_id   String,
    type        LowCardinality(String),
    strength    Float32  DEFAULT 1.0,
    evidence    String   DEFAULT '' CODEC(ZSTD(3)),
    created_at  Int64    CODEC(DoubleDelta, ZSTD(1)),
    updated_at  Int64    DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),
    provenance  LowCardinality(String) DEFAULT 'EXTRACTED',
    confidence  Float32  DEFAULT 1.0,
    extractor   String   DEFAULT '',

    CONSTRAINT chk_rel_type CHECK type IN ('supersedes','contradicts','extends','related','caused_by','rationale_for'),
    CONSTRAINT chk_provenance CHECK provenance IN ('USER','EXTRACTED','INFERRED','AMBIGUOUS'),

    INDEX idx_target target_id TYPE bloom_filter(0.01) GRANULARITY 1
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (source_id, target_id, type);

-- Search log: partitioned by month so the TTL only drops whole parts (cheap).
-- Retention is 3 months (TTL counts from the start of the month).

CREATE TABLE IF NOT EXISTS search_log
(
    id           String,
    query        String                  CODEC(ZSTD(3)),
    project      LowCardinality(String),
    result_types Array(String)           DEFAULT [],
    result_count UInt32,
    created_at   Int64                   CODEC(DoubleDelta, ZSTD(1))
)
ENGINE = MergeTree()
PARTITION BY toYYYYMM(toDateTime(created_at / 1000))
ORDER BY (project, created_at)
TTL toStartOfMonth(toDateTime(created_at / 1000)) + INTERVAL 3 MONTH
SETTINGS index_granularity = 8192, ttl_only_drop_parts = 1;

CREATE TABLE IF NOT EXISTS sync_manifest
(
    node_id      String,
    last_sync_at Int64    DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),
    obs_count    UInt32   DEFAULT 0,
    checksum     String   DEFAULT ''
)
ENGINE = ReplacingMergeTree(last_sync_at)
ORDER BY node_id;

CREATE TABLE IF NOT EXISTS eval_datasets
(
    id           String,
    questions    String,   -- JSON
    generated_at Int64    CODEC(DoubleDelta, ZSTD(1)),
    obs_count    UInt32,
    embedder     String
)
ENGINE = MergeTree()
ORDER BY (generated_at, id);

CREATE TABLE IF NOT EXISTS eval_results
(
    id         String,
    dataset_id String,
    strategy   String,
    results    String,   -- JSON
    created_at Int64     CODEC(DoubleDelta, ZSTD(1))
)
ENGINE = MergeTree()
ORDER BY (dataset_id, created_at, id);

CREATE TABLE IF NOT EXISTS beliefs
(
    id              String,
    project         LowCardinality(String),
    statement       String                  CODEC(ZSTD(3)),
    confidence      Float32 DEFAULT 0.5,
    evidence_ids    String   DEFAULT '[]',  -- JSON array
    contradicted_by String   DEFAULT '[]',  -- JSON array
    pinned          UInt8    DEFAULT 0,
    created_at      Int64    CODEC(DoubleDelta, ZSTD(1)),
    updated_at      Int64    DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),
    deleted_at      Int64    DEFAULT 0 CODEC(DoubleDelta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (project, id);

CREATE TABLE IF NOT EXISTS working_memory_log
(
    id           String,
    session_id   String,
    project      LowCardinality(String),
    flushed_at   Int64    CODEC(DoubleDelta, ZSTD(1)),
    staged_count UInt32   DEFAULT 0,
    context_json String   DEFAULT '' CODEC(ZSTD(3))
)
ENGINE = MergeTree()
ORDER BY (project, session_id, flushed_at);

-- Embedding queue (outbox for TEI). Embedding is app-side: the app inserts the
-- observation (and optionally a queue row), calls TEI /embed itself and writes
-- the vectors into vectors_root|wing|room|drawer. ClickHouse SQL UDFs cannot
-- call HTTP, so there is no in-engine TEI call; if TEI is down, observation
-- inserts still succeed and the queue retries.
-- ORDER BY (obs_id, level) and NOT (status, ...): with status in the key the
-- pending and done rows of one (obs_id, level) never merge (verified on chDB
-- 26.11). Reads must use FINAL, and every queue write must set updated_at
-- (ties are ambiguous). A legacy-key table is NOT swapped here — section 0c
-- aborts and clickhouse_queue_migrate.sql does it once with workers stopped.

CREATE TABLE IF NOT EXISTS embedding_queue
(
    obs_id       String,
    content_hash String,
    level        LowCardinality(String),   -- root|wing|room|drawer
    status       LowCardinality(String) DEFAULT 'pending',   -- pending|done|failed
    attempts     UInt32   DEFAULT 0,
    queued_at    Int64    CODEC(DoubleDelta, ZSTD(1)),
    updated_at   Int64    DEFAULT 0 CODEC(DoubleDelta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (obs_id, level);

-- ── 2. Catch-up: columns + CHECKs added after v0.1 ────────────────
-- No-ops on a fresh install. They only matter for deployments whose tables
-- already have the right keys (section 0) but were created by an older version.
--
-- CHECK repair: unlike Postgres, a CREATE TABLE constraint is NOT replaced by
-- a later file — an old install without 'rationale'/'rationale_for' would
-- reject them forever (reproduced on chDB 26.11). DROP + ADD is idempotent
-- (verified: re-running accepts 'rationale_for' both times).

ALTER TABLE observations DROP CONSTRAINT IF EXISTS chk_type;
ALTER TABLE observations ADD CONSTRAINT chk_type CHECK type IN ('bugfix','architecture','decision','pattern','config','discovery','learning','rationale');
ALTER TABLE observations DROP CONSTRAINT IF EXISTS chk_scope;
ALTER TABLE observations ADD CONSTRAINT chk_scope CHECK scope IN ('project','personal');
ALTER TABLE observations DROP CONSTRAINT IF EXISTS chk_privacy;
ALTER TABLE observations ADD CONSTRAINT chk_privacy CHECK privacy IN ('public','local','session','redacted');
ALTER TABLE relations DROP CONSTRAINT IF EXISTS chk_rel_type;
ALTER TABLE relations ADD CONSTRAINT chk_rel_type CHECK type IN ('supersedes','contradicts','extends','related','caused_by','rationale_for');
ALTER TABLE relations DROP CONSTRAINT IF EXISTS chk_provenance;
ALTER TABLE relations ADD CONSTRAINT chk_provenance CHECK provenance IN ('USER','EXTRACTED','INFERRED','AMBIGUOUS');

ALTER TABLE observations ADD COLUMN IF NOT EXISTS saliency Float32 DEFAULT 0.5;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS pinned UInt8 DEFAULT 0;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS relation_degree UInt32 DEFAULT 0;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS contradiction_count UInt32 DEFAULT 0;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS project_centrality Float32 DEFAULT 0;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS evidence_count UInt32 DEFAULT 1;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS merged_from String DEFAULT '';
ALTER TABLE observations ADD COLUMN IF NOT EXISTS superseded_by String DEFAULT '';

ALTER TABLE sessions ADD COLUMN IF NOT EXISTS last_activity Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS beliefs_formed String DEFAULT '[]';
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS episode_id String DEFAULT '';

ALTER TABLE relations ADD COLUMN IF NOT EXISTS provenance LowCardinality(String) DEFAULT 'EXTRACTED';
ALTER TABLE relations ADD COLUMN IF NOT EXISTS confidence Float32 DEFAULT 1.0;
ALTER TABLE relations ADD COLUMN IF NOT EXISTS extractor String DEFAULT '';

ALTER TABLE vectors_root   ADD COLUMN IF NOT EXISTS project LowCardinality(String) DEFAULT '';
ALTER TABLE vectors_root   ADD COLUMN IF NOT EXISTS content_hash String DEFAULT '';
ALTER TABLE vectors_root   ADD COLUMN IF NOT EXISTS model String DEFAULT '';
ALTER TABLE vectors_wing   ADD COLUMN IF NOT EXISTS project LowCardinality(String) DEFAULT '';
ALTER TABLE vectors_wing   ADD COLUMN IF NOT EXISTS content_hash String DEFAULT '';
ALTER TABLE vectors_wing   ADD COLUMN IF NOT EXISTS model String DEFAULT '';
ALTER TABLE vectors_room   ADD COLUMN IF NOT EXISTS project LowCardinality(String) DEFAULT '';
ALTER TABLE vectors_room   ADD COLUMN IF NOT EXISTS content_hash String DEFAULT '';
ALTER TABLE vectors_room   ADD COLUMN IF NOT EXISTS model String DEFAULT '';
ALTER TABLE vectors_drawer ADD COLUMN IF NOT EXISTS project LowCardinality(String) DEFAULT '';
ALTER TABLE vectors_drawer ADD COLUMN IF NOT EXISTS content_hash String DEFAULT '';
ALTER TABLE vectors_drawer ADD COLUMN IF NOT EXISTS model String DEFAULT '';

-- Skip indexes added after v0.1 (no-ops when the CREATE TABLE already has them).
ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_id id TYPE bloom_filter(0.01) GRANULARITY 1;
ALTER TABLE sessions ADD INDEX IF NOT EXISTS idx_sess_started started_at TYPE minmax GRANULARITY 1;
-- Text indexes (CH >= 26.2). ADD INDEX IF NOT EXISTS does not backfill existing
-- parts; on pre-existing tables run, per index:
--   ALTER TABLE observations MATERIALIZE INDEX idx_title_text;  (idem content/topic)
ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_title_text lower(title) TYPE text(tokenizer = 'splitByNonAlpha') GRANULARITY 1;
ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_content_text lower(content) TYPE text(tokenizer = 'splitByNonAlpha') GRANULARITY 1;
ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_topic_text lower(topic_key) TYPE text(tokenizer = 'splitByNonAlpha') GRANULARITY 1;

-- ── 3. Version column default ─────────────────────────────────────
-- Metadata-only. Undoes a DEFAULT now() that an earlier migration applied.

ALTER TABLE observations   MODIFY COLUMN updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE sessions       MODIFY COLUMN updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE relations      MODIFY COLUMN updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE beliefs        MODIFY COLUMN updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE vectors_root   MODIFY COLUMN updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE vectors_wing   MODIFY COLUMN updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE vectors_room   MODIFY COLUMN updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE vectors_drawer MODIFY COLUMN updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE embedding_queue MODIFY COLUMN updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1));

-- ── 4. Decay candidates ───────────────────────────────────────────
-- Plain VIEW, not a MATERIALIZED VIEW: an MV only sees newly inserted blocks,
-- so rows whose strength decayed would never leave it (stale), and FINAL is
-- not allowed inside MVs anyway (rejected since 24.x). The VIEW dedups via
-- FINAL on every read. Same predicate as archivable_observations in PG/SQLite
-- (v0.3): a pinned or high-saliency observation is never a decay candidate
-- even if its strength is low.
-- CREATE OR REPLACE is atomic, and on CH >= 26 also replaces an old
-- MATERIALIZED VIEW of the same name (on older versions guard 0d aborts first).

CREATE OR REPLACE VIEW weak_observations AS
SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed, archived_at
FROM observations FINAL
WHERE deleted_at = 0 AND archived_at = 0 AND pinned = 0
  AND superseded_by = '' AND strength < 0.5 AND saliency < 0.3;
