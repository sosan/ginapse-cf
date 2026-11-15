-- ─────────────────────────────────────────────────────────────────
-- Ginapse schema — ScyllaDB / Cassandra (write path)
-- Handles high-frequency writes: decay state, search log, sessions
--
-- ScyllaDB is the write path. ClickHouse is the read/analytics path.
-- Observations and vectors live in ClickHouse.
-- Counters, search log, and session state live here.
--
-- Requirements: ScyllaDB 5.x+ or Cassandra 4.x+
--
-- Run:
--   cqlsh -f migrations/001_init_scylla.cql
--   # or
--   docker exec -i scylla cqlsh < migrations/001_init_scylla.cql
-- ─────────────────────────────────────────────────────────────────

CREATE KEYSPACE IF NOT EXISTS ginapse
  WITH replication = {
    'class': 'NetworkTopologyStrategy',
    'datacenter1': 3    -- adjust to your DC name and RF
  }
  AND durable_writes = true;

USE ginapse;

-- ── Decay state ───────────────────────────────────────────────────
-- High-frequency updates: every mem_search reinforces memories.
-- Uses Cassandra counters for lock-free concurrent increments.

CREATE TABLE IF NOT EXISTS decay_state (
  obs_id        text,
  strength      float,
  last_accessed bigint,
  archived_at   bigint,
  updated_at    bigint,
  PRIMARY KEY (obs_id)
) WITH default_time_to_live = 0
  AND compaction = {
    'class': 'LeveledCompactionStrategy'  -- good for high update rate
  };

-- Separate counter table (Cassandra requirement — counters can't mix with regular cols)
CREATE TABLE IF NOT EXISTS decay_counters (
  obs_id       text,
  access_count counter,
  PRIMARY KEY (obs_id)
);

-- ── Search log ────────────────────────────────────────────────────
-- Append-only. One row per search. TTL: 90 days.
-- Used for preference pattern extraction (hybrid v4 signal 4).

CREATE TABLE IF NOT EXISTS search_log (
  project     text,
  created_at  bigint,
  id          uuid,
  query       text,
  result_types list<text>,
  result_count int,
  PRIMARY KEY ((project), created_at, id)
) WITH CLUSTERING ORDER BY (created_at DESC)
  AND default_time_to_live = 7776000  -- 90 days
  AND compaction = {
    'class': 'TimeWindowCompactionStrategy',
    'compaction_window_unit': 'DAYS',
    'compaction_window_size': 7
  };

-- ── Session state ─────────────────────────────────────────────────
-- Active session metadata — updated frequently during a session.

CREATE TABLE IF NOT EXISTS session_state (
  session_id   text,
  project      text,
  agent        text,
  started_at   bigint,
  ended_at     bigint,
  last_active  bigint,
  PRIMARY KEY (session_id)
) WITH default_time_to_live = 2592000;  -- 30 days TTL

-- Index for querying sessions by project
CREATE INDEX IF NOT EXISTS ON session_state (project);

-- ── Sync cursors ──────────────────────────────────────────────────
-- Tracks last sync position per node — avoids full scans on pull.

CREATE TABLE IF NOT EXISTS sync_cursors (
  node_id      text,
  last_sync_at bigint,
  checksum     text,
  PRIMARY KEY (node_id)
);

-- ── Preference patterns (materialized) ───────────────────────────
-- Pre-aggregated access counts per project + obs_type.
-- Updated on every search — counter table for concurrency safety.

CREATE TABLE IF NOT EXISTS preference_counters (
  project      text,
  obs_type     text,
  topic_family text,
  access_count counter,
  PRIMARY KEY ((project), obs_type, topic_family)
);
