-- Migration 004 — v0.3 Episodic Memory
-- Safe to run on existing v0.2 databases (ADD COLUMN IF NOT EXISTS)

-- Add superseded_by column to observations
ALTER TABLE observations ADD COLUMN IF NOT EXISTS superseded_by TEXT;

-- Sessions gain episodic fields
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS beliefs_formed TEXT NOT NULL DEFAULT '[]';
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS episode_id TEXT;

-- Beliefs table (v0.3)
CREATE TABLE IF NOT EXISTS beliefs (
  id               TEXT PRIMARY KEY,
  project          TEXT NOT NULL,
  statement        TEXT NOT NULL,
  confidence       REAL NOT NULL DEFAULT 0.5,
  evidence_ids      TEXT NOT NULL DEFAULT '[]',
  contradicted_by   TEXT NOT NULL DEFAULT '[]',
  pinned           INTEGER NOT NULL DEFAULT 0,
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL,
  deleted_at       INTEGER
);
CREATE INDEX IF NOT EXISTS idx_beliefs_project ON beliefs(project, confidence DESC) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_beliefs_confidence ON beliefs(confidence DESC) WHERE deleted_at IS NULL;

-- Re-create archivable_observations view with superseded_by column
DROP VIEW IF EXISTS archivable_observations;
CREATE VIEW archivable_observations AS
  SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed
  FROM observations
  WHERE deleted_at IS NULL AND archived_at IS NULL
    AND pinned = 0 AND superseded_by IS NULL
    AND strength < 0.5 AND saliency < 0.3;
