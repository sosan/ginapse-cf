-- 004_v0.10_ch.sql — ClickHouse: version-column defaults for existing installs.
--
-- Run with: clickhouse-client --database ginapse --multiquery < 004_v0.10_ch.sql
--
-- ReplacingMergeTree uses updated_at as the version column. Rows inserted
-- without an explicit updated_at used to tie at 0, so argMax(score, updated_at)
-- could not order versions. 001_init_ch.sql now declares
-- DEFAULT toUnixTimestamp64Milli(now64(3)); this migration applies the same
-- default to existing tables (verified on chDB 26.11).
--
-- embedding_queue is recreated with ORDER BY (obs_id, level) instead of
-- (status, obs_id, level): with status in the key, pending and done rows of
-- the same (obs_id, level) never merge (verified on chDB 26.11). The table is
-- transient, so DROP + CREATE loses nothing. Reads must use FINAL.

ALTER TABLE observations MODIFY COLUMN updated_at Int64 DEFAULT toUnixTimestamp64Milli(now64(3)) CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE relations    MODIFY COLUMN updated_at Int64 DEFAULT toUnixTimestamp64Milli(now64(3)) CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE beliefs      MODIFY COLUMN updated_at Int64 DEFAULT toUnixTimestamp64Milli(now64(3)) CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE sessions     MODIFY COLUMN updated_at Int64 DEFAULT toUnixTimestamp64Milli(now64(3)) CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE vectors_root   MODIFY COLUMN updated_at Int64 DEFAULT toUnixTimestamp64Milli(now64(3)) CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE vectors_wing   MODIFY COLUMN updated_at Int64 DEFAULT toUnixTimestamp64Milli(now64(3)) CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE vectors_room   MODIFY COLUMN updated_at Int64 DEFAULT toUnixTimestamp64Milli(now64(3)) CODEC(DoubleDelta, ZSTD(1));
ALTER TABLE vectors_drawer MODIFY COLUMN updated_at Int64 DEFAULT toUnixTimestamp64Milli(now64(3)) CODEC(DoubleDelta, ZSTD(1));

DROP TABLE IF EXISTS embedding_queue;
CREATE TABLE embedding_queue
(
    obs_id       String,
    content_hash String,
    level        LowCardinality(String),
    status       LowCardinality(String) DEFAULT 'pending',
    attempts     UInt32   DEFAULT 0,
    queued_at    Int64    CODEC(DoubleDelta, ZSTD(1)),
    updated_at   Int64    DEFAULT toUnixTimestamp64Milli(now64(3)) CODEC(DoubleDelta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (obs_id, level);
