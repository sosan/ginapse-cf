-- ─────────────────────────────────────────────────────────────────
-- Ginapse schema — ClickHouse (self-hosted / VPS)
-- Unifies IStore + IVectorStore in a single system
--
-- Requirements:
--   ClickHouse >= 23.x  (vector search via usearch index)
--
-- Run:
--   clickhouse-client --query "$(cat migrations/001_init_ch.sql)"
--
-- Or via HTTP:
--   curl -X POST http://localhost:8123 --data-binary @migrations/001_init_ch.sql
-- ─────────────────────────────────────────────────────────────────

-- ── Observations ──────────────────────────────────────────────────
-- ReplacingMergeTree: upserts on (id) — handles topic_key updates
-- and sync imports cleanly without explicit DELETE+INSERT

CREATE TABLE IF NOT EXISTS observations
(
    id              String,
    title           String,
    type            LowCardinality(String),   -- bugfix/architecture/decision/...
    content         String,
    verbatim        String         DEFAULT '',
    topic_key       String         DEFAULT '',
    scope           LowCardinality(String)    DEFAULT 'project',
    project         LowCardinality(String),
    room            String         DEFAULT '',
    session_id      String,
    agent           LowCardinality(String)    DEFAULT '',
    prompt_context  String         DEFAULT '',
    privacy         LowCardinality(String)    DEFAULT 'public',
    content_hash    String,

    -- Decay state (Ebbinghaus)
    strength        Float32        DEFAULT 1.0,
    access_count    UInt32         DEFAULT 0,
    last_accessed   Int64,
    archived_at     Int64          DEFAULT 0,   -- 0 = not archived

    -- Hygiene
    duplicate_count UInt32         DEFAULT 0,
    revision_count  UInt32         DEFAULT 0,
    last_seen_at    Int64          DEFAULT 0,
    deleted_at      Int64          DEFAULT 0,   -- 0 = not deleted

    created_at      Int64,
    updated_at      Int64,

    -- ── Full-text search tokens ────────────────────────────────
    -- ClickHouse tokenbf_v1 bloom filter for fast keyword search
    INDEX idx_title_fts   title   TYPE tokenbf_v1(8192, 3, 0) GRANULARITY 4,
    INDEX idx_content_fts content TYPE tokenbf_v1(32768, 3, 0) GRANULARITY 4,
    INDEX idx_topic_fts   topic_key TYPE tokenbf_v1(4096, 3, 0) GRANULARITY 4,

    -- ── Trigram index for LIKE queries ─────────────────────────
    INDEX idx_title_ngram title TYPE ngrambf_v1(4, 8192, 3, 0) GRANULARITY 4
)
ENGINE = ReplacingMergeTree(updated_at)
PRIMARY KEY (project, type, created_at)
ORDER BY (project, type, created_at, id)
SETTINGS index_granularity = 8192;

-- ── Vectors ───────────────────────────────────────────────────────
-- One table per palace level — keeps indexes small and fast.
-- Float32 array: 768 dims × 4 bytes = 3KB per vector, compressed ~1KB.

CREATE TABLE IF NOT EXISTS vectors_root
(
    obs_id   String,
    vector   Array(Float32),
    INDEX    ann_idx vector TYPE usearch('cosineDistance', 'f32', 'hnsw', 768)
                           GRANULARITY 1
)
ENGINE = MergeTree()
ORDER BY obs_id
SETTINGS index_granularity = 512;

CREATE TABLE IF NOT EXISTS vectors_wing
(
    obs_id   String,
    vector   Array(Float32),
    INDEX    ann_idx vector TYPE usearch('cosineDistance', 'f32', 'hnsw', 768)
                           GRANULARITY 1
)
ENGINE = MergeTree()
ORDER BY obs_id
SETTINGS index_granularity = 512;

CREATE TABLE IF NOT EXISTS vectors_room
(
    obs_id   String,
    vector   Array(Float32),
    INDEX    ann_idx vector TYPE usearch('cosineDistance', 'f32', 'hnsw', 768)
                           GRANULARITY 1
)
ENGINE = MergeTree()
ORDER BY obs_id
SETTINGS index_granularity = 512;

CREATE TABLE IF NOT EXISTS vectors_drawer
(
    obs_id   String,
    vector   Array(Float32),
    INDEX    ann_idx vector TYPE usearch('cosineDistance', 'f32', 'hnsw', 768)
                           GRANULARITY 1
)
ENGINE = MergeTree()
ORDER BY obs_id
SETTINGS index_granularity = 512;

-- ── Sessions ──────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS sessions
(
    id           String,
    project      LowCardinality(String),
    agent        LowCardinality(String)  DEFAULT '',
    summary      String                  DEFAULT '',
    goal         String                  DEFAULT '',
    discoveries  String                  DEFAULT '',
    accomplished String                  DEFAULT '',
    next_steps   String                  DEFAULT '',
    files        String                  DEFAULT '',
    started_at   Int64,
    ended_at     Int64                   DEFAULT 0
)
ENGINE = ReplacingMergeTree(started_at)
ORDER BY (project, id);

-- ── Relations ─────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS relations
(
    source_id   String,
    target_id   String,
    type        LowCardinality(String),
    strength    Float32  DEFAULT 1.0,
    evidence    String,
    created_at  Int64,
    provenance  LowCardinality(String) DEFAULT 'EXTRACTED',
    confidence  Float32 DEFAULT 1.0,
    extractor   Nullable(String),

    INDEX idx_source source_id TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_target target_id TYPE bloom_filter(0.01) GRANULARITY 1
)
ENGINE = ReplacingMergeTree(created_at)
ORDER BY (source_id, target_id, type);

-- ── Search log (preference patterns) ─────────────────────────────

CREATE TABLE IF NOT EXISTS search_log
(
    id           String,
    query        String,
    project      LowCardinality(String),
    result_types String,   -- JSON array
    result_count UInt32,
    created_at   Int64
)
ENGINE = MergeTree()
ORDER BY (project, created_at)
TTL toDateTime(created_at / 1000) + INTERVAL 90 DAY;  -- auto-expire after 90 days

-- ── Sync manifest ─────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS sync_manifest
(
    node_id      String,
    last_sync_at Int64    DEFAULT 0,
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
    generated_at Int64,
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
    created_at Int64
)
ENGINE = MergeTree()
ORDER BY (dataset_id, created_at, id);

-- ── Materialized view: decay candidates ───────────────────────────
-- Pre-computes weak observations for the decay job — fast daily scan

CREATE MATERIALIZED VIEW IF NOT EXISTS weak_observations
ENGINE = MergeTree()
ORDER BY (strength, project)
POPULATE
AS SELECT id, project, type, strength, access_count, last_accessed, archived_at
   FROM observations FINAL
   WHERE deleted_at = 0 AND archived_at = 0 AND strength < 0.5;
