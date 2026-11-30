-- 004_v0.10_ch.sql — ClickHouse: fix embedding_queue key + write rule for the
-- ReplacingMergeTree version column.
--
-- Run with: clickhouse-client --database ginapse --multiquery < 004_v0.10_ch.sql
-- Idempotent: safe to re-run (verified on chDB 26.11: old queue with 500
-- pending + 1 done -> 499 + 1; no queue; already migrated; each run twice).
--
-- WRITE RULE for updated_at (the version column of every ReplacingMergeTree
-- here): only a CONTENT change bumps updated_at. State writes (access_count /
-- last_accessed / strength / archived_at) must reinsert the row keeping the
-- updated_at they read; imports and sync set it explicitly. A stale access
-- write that bumps updated_at wins the merge and silently overwrites a newer
-- concurrent edit (lost update, verified on chDB 26.11). The Go adapter
-- implements this via updateState (UpdateDecay/Archive preserve updated_at).
-- Do NOT add DEFAULT toUnixTimestamp64Milli(now64(3)) to updated_at: an
-- omitted updated_at would then win over every explicit version.
--
-- embedding_queue: ORDER BY (status, obs_id, level) never merges the pending
-- and done rows of the same (obs_id, level) — both stay visible even after
-- OPTIMIZE FINAL. Fixed key is (obs_id, level); reads must use FINAL.
-- The old table is NOT dropped: the latest state per (obs_id, level) is
-- copied into a new table and swapped in with EXCHANGE TABLES, so pending
-- work survives the migration.

-- Ensure the old table exists (no-op when present, empty when the install
-- never created it) so the INSERT/EXCHANGE below always has a source.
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

-- Latest version per (obs_id, level) from the old queue: pending work survives.
INSERT INTO embedding_queue_v2
SELECT obs_id, any(content_hash), level, argMax(status, updated_at),
       argMax(attempts, updated_at), any(queued_at), argMax(updated_at, updated_at)
FROM embedding_queue
GROUP BY obs_id, level;

EXCHANGE TABLES embedding_queue AND embedding_queue_v2;
DROP TABLE embedding_queue_v2;
