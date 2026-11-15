-- Migration 003 — v0.2 cognitive layer
-- D1-compatible copy: D1 does not support ALTER TABLE ... ADD COLUMN IF NOT EXISTS,
-- so the IF NOT EXISTS clause is dropped. Safe for a fresh D1 database
-- (migrations run once in order).

ALTER TABLE observations ADD COLUMN saliency REAL NOT NULL DEFAULT 0.5;
ALTER TABLE observations ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0;
ALTER TABLE observations ADD COLUMN relation_degree INTEGER NOT NULL DEFAULT 0;
ALTER TABLE observations ADD COLUMN contradiction_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE observations ADD COLUMN project_centrality REAL NOT NULL DEFAULT 0.0;
ALTER TABLE observations ADD COLUMN evidence_count INTEGER NOT NULL DEFAULT 1;
ALTER TABLE observations ADD COLUMN merged_from TEXT;

CREATE TABLE IF NOT EXISTS beliefs (
  id TEXT PRIMARY KEY, project TEXT NOT NULL, statement TEXT NOT NULL,
  confidence REAL NOT NULL DEFAULT 0.5, evidence_ids TEXT NOT NULL DEFAULT '[]',
  contradicted_by TEXT NOT NULL DEFAULT '[]', pinned INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, deleted_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_beliefs_project ON beliefs(project, confidence DESC) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS working_memory_log (
  id TEXT PRIMARY KEY, session_id TEXT NOT NULL, project TEXT NOT NULL,
  flushed_at INTEGER NOT NULL, staged_count INTEGER NOT NULL DEFAULT 0, context_json TEXT
);

CREATE INDEX IF NOT EXISTS idx_saliency ON observations(saliency, pinned) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_pinned ON observations(project, pinned) WHERE pinned = 1 AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_evidence_count ON observations(evidence_count DESC) WHERE deleted_at IS NULL;

DROP VIEW IF EXISTS archivable_observations;
CREATE VIEW archivable_observations AS
  SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed
  FROM observations
  WHERE deleted_at IS NULL AND archived_at IS NULL AND pinned = 0 AND strength < 0.5 AND saliency < 0.3;
