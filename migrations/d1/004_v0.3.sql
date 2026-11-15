-- Migration 004 — v0.3 Episodic Memory
-- D1-compatible copy: the base schema in 001_init.sql ALREADY defines
-- observations.superseded_by, sessions.beliefs_formed, sessions.episode_id,
-- and the beliefs table (001_init.sql is already v0.3+). Those ADD COLUMN /
-- CREATE TABLE statements would duplicate and fail on D1 ("duplicate column
-- name"). They are omitted here; only the idempotent view refresh remains.
-- (The original migrations/004_v0.3.sql keeps the full form for better-sqlite3,
-- which tolerates ADD COLUMN IF NOT EXISTS.)

-- Re-create archivable_observations view with superseded_by column
DROP VIEW IF EXISTS archivable_observations;
CREATE VIEW archivable_observations AS
  SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed
  FROM observations
  WHERE deleted_at IS NULL AND archived_at IS NULL
    AND pinned = 0 AND superseded_by IS NULL
    AND strength < 0.5 AND saliency < 0.3;
