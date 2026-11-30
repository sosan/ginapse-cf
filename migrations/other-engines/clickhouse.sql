-- ─────────────────────────────────────────────────────────────────
-- Ginapse schema — ClickHouse (self-hosted / VPS)
-- Unifies IStore + IVectorStore in a single system
--
-- Requirements:
--   ClickHouse >= 24.8 for the base schema.
--   ClickHouse >= 25.8 (LTS) if you enable the optional vector_similarity
--   ANN index on the vectors_* tables (see commented INDEX lines below).
--   Verified against 24.10.2.80 and 25.8.33.6:
--     - usearch(...) index type was REMOVED in 25.x — do not use it.
--     - vector_similarity('hnsw','cosineDistance',<dims>) is GA in 25.8.
--
-- Run (multi-statement — clickhouse-client only; the HTTP interface accepts
-- ONE statement per request):
--   clickhouse-client --multiquery < migrations/other-engines/clickhouse.sql
--   clickhouse-client --database ginapse --multiquery < .../clickhouse.sql
--
-- Single consolidated, IDEMPOTENT schema: safe on fresh installs AND on top
-- of an existing deployment (CREATE IF NOT EXISTS / OR REPLACE / EXCHANGE).
--
-- Notes:
--   - ReplacingMergeTree dedups on the FULL ORDER BY key. observations is
--     ORDER BY (project, id), so upserts by id really replace. ClickHouse
--     has no UNIQUE constraint: the (topic_key, project, scope) upsert is
--     enforced by the application (find-then-update), not the engine.
--   - WRITE RULE for updated_at (ReplacingMergeTree version): only a CONTENT
--     change bumps it. State writes (strength/access_count/last_accessed/
--     archived_at) re-INSERT the row keeping the updated_at they read; imports
--     and sync set it explicitly. A stale access write that bumps updated_at
--     wins the merge and silently overwrites a newer concurrent edit (lost
--     update, verified on chDB 26.11). Do NOT add DEFAULT now() to updated_at.
--     The Go adapter implements this (updateState).
-- ─────────────────────────────────────────────────────────────────

-- ── Observations ──────────────────────────────────────────────────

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
    contradiction_count UInt32     DEFAULT 0,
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
    INDEX idx_created  created_at  TYPE minmax GRANULARITY 1,
    INDEX idx_obs_session session_id   TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_obs_hash  content_hash   TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_obs_topic topic_key      TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_obs_room  room           TYPE bloom_filter(0.01) GRANULARITY 1
)
ENGINE = ReplacingMergeTree(updated_at)
PRIMARY KEY (project, id)
ORDER BY (project, id)
SETTINGS index_granularity = 8192;

-- ── Vectors ───────────────────────────────────────────────────────
-- One table per palace level. ReplacingMergeTree so re-embedding an
-- observation replaces its row instead of accumulating duplicates.
--
-- ANN index (optional, ClickHouse >= 25.8): uncomment and set dims to your
-- embedder's output (768 for bge-base/TEI, 1024 for e5-large, 256 for the
-- Go hash embedder). Do NOT add GRANULARITY 1 — one index per part is the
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

CREATE TABLE IF NOT EXISTS vectors_wing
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

CREATE TABLE IF NOT EXISTS vectors_room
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

CREATE TABLE IF NOT EXISTS vectors_drawer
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

-- ── Sessions ──────────────────────────────────────────────────────
-- ReplacingMergeTree version is updated_at (NOT started_at, which never
-- changes — otherwise last-insert wins arbitrarily).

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
    updated_at   Int64                   DEFAULT 0 CODEC(DoubleDelta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (project, id);

-- ── Relations ─────────────────────────────────────────────────────
-- idx_source dropped: source_id is already the prefix of ORDER BY.
-- No FK/cascade in ClickHouse — deleting an observation must clean its
-- relations and vectors from the application.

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

-- ── Search log (preference patterns) ─────────────────────────────
-- Partitioned by month so the TTL only drops whole parts (cheap).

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

-- ── Sync manifest ─────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS sync_manifest
(
    node_id      String,
    last_sync_at Int64    DEFAULT 0 CODEC(DoubleDelta, ZSTD(1)),
    obs_count    UInt32   DEFAULT 0,
    checksum     String   DEFAULT ''
)
ENGINE = ReplacingMergeTree(last_sync_at)
ORDER BY node_id;

-- ── Eval ──────────────────────────────────────────────────────────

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

-- ── Beliefs (consolidation output) ────────────────────────────────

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

-- ── Working memory log (v0.2) ─────────────────────────────────────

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

-- ── Decay candidates ──────────────────────────────────────────────
-- Plain VIEW, not a MATERIALIZED VIEW: an MV only sees newly inserted
-- blocks, so rows whose strength decayed would never leave it (stale),
-- and FINAL is not allowed inside MVs anyway (rejected since 24.x).
-- The VIEW dedups via FINAL on every read.

-- Same predicate as archivable_observations in PG/SQLite (v0.3): a pinned or
-- high-saliency observation must never be a decay candidate even if its
-- strength is low.
-- CREATE OR REPLACE: atomic, and on CH >= 26 also replaces an old
-- MATERIALIZED VIEW of the same name.
CREATE OR REPLACE VIEW weak_observations AS
SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed, archived_at
FROM observations FINAL
WHERE deleted_at = 0 AND archived_at = 0 AND pinned = 0
  AND superseded_by = '' AND strength < 0.5 AND saliency < 0.3;

-- ── Embedding queue (outbox for TEI) ──────────────────────────────
-- Embedding is app-side: the app inserts the observation (and optionally a
-- queue row), calls TEI /embed itself, and writes the vectors into
-- vectors_root|wing|room|drawer. CH SQL UDFs cannot call HTTP, so there is
-- no in-engine TEI call; if TEI is down, observation inserts still succeed
-- and the queue retries.
--
-- ORDER BY (obs_id, level) — NOT (status, ...): with status in the key the
-- pending and done rows of the same (obs_id, level) never merge (verified on
-- chDB 26.11). Reads must use FINAL. The EXCHANGE below migrates an existing
-- old-key table keeping the latest state per (obs_id, level) (pending work
-- survives). Fresh install: no-op swap of empty tables. Re-run: full copy
-- into v2 and swap back — data preserved, key stays (obs_id, level).

CREATE TABLE IF NOT EXISTS embedding_queue
(
    obs_id       String,
    content_hash String,
    level        LowCardinality(String),
    status       LowCardinality(String) DEFAULT 'pending',
    attempts     UInt32   DEFAULT 0,
    queued_at    Int64    CODEC(DoubleDelta, ZSTD(1)),
    updated_at   Int64    DEFAULT 0 CODEC(DoubleDelta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (status, obs_id, level);

CREATE TABLE IF NOT EXISTS embedding_queue_v2
(
    obs_id       String,
    content_hash String,
    level        LowCardinality(String),
    status       LowCardinality(String) DEFAULT 'pending',
    attempts     UInt32   DEFAULT 0,
    queued_at    Int64    CODEC(DoubleDelta, ZSTD(1)),
    updated_at   Int64    DEFAULT 0 CODEC(DoubleDelta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (obs_id, level);

INSERT INTO embedding_queue_v2
SELECT obs_id, any(content_hash), level, argMax(status, updated_at),
       argMax(attempts, updated_at), any(queued_at), argMax(updated_at, updated_at)
FROM embedding_queue
GROUP BY obs_id, level;

EXCHANGE TABLES embedding_queue AND embedding_queue_v2;
DROP TABLE embedding_queue_v2;
