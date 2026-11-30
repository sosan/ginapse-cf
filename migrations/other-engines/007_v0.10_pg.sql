-- Migration 007 — v0.10 schema drift repair + missing indexes (PostgreSQL)
-- Run after 001..006, always with: psql -v ON_ERROR_STOP=1 -1 -f 007_v0.10_pg.sql
-- Idempotent: safe to re-run.
--
-- Findings verified against PostgreSQL 16.15 (external schema review):
--  1. Installs from before v0.5 keep the OLD CHECK constraints: the DB rejects
--     type='rationale' and relation type='rationale_for' even though the app
--     allows them ("the old CHECK is not rewritten" was only a comment in 005).
--  2. relations.provenance got no CHECK when 005 added the column on old
--     installs (001 has it inline, 005 does not).
--  3. beliefs.evidence_ids / contradicted_by had no GIN index: "which beliefs
--     cite this observation" was a seq scan (confirmed used after this fix).
--  4. sessions had no index besides the PK; per-project timelines seq-scanned.
--
-- NOTE (not fixed here, by design): re-running 005_v0.5_edge_provenance_pg.sql
-- overwrites later manual edits of relations (provenance/confidence/extractor).
-- 005 is already published, so the one-line fix (add `WHERE extractor IS NULL`
-- to its UPDATE) is left to the app's migration runner / schema_migrations below.

CREATE TABLE IF NOT EXISTS schema_migrations (
  name       TEXT PRIMARY KEY,
  applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 1+2. CHECK constraints (drop-then-add is idempotent and validates existing rows)
ALTER TABLE observations DROP CONSTRAINT IF EXISTS observations_type_check;
ALTER TABLE observations ADD CONSTRAINT observations_type_check CHECK (type IN (
  'bugfix','architecture','decision','pattern','config','discovery','learning','rationale'
));

ALTER TABLE relations DROP CONSTRAINT IF EXISTS relations_type_check;
ALTER TABLE relations ADD CONSTRAINT relations_type_check CHECK (type IN (
  'supersedes','contradicts','extends','related','caused_by','rationale_for'
));

ALTER TABLE relations DROP CONSTRAINT IF EXISTS relations_provenance_check;
ALTER TABLE relations ADD CONSTRAINT relations_provenance_check
  CHECK (provenance IN ('USER','EXTRACTED','INFERRED','AMBIGUOUS'));

-- 3. GIN on the JSONB arrays of beliefs
CREATE INDEX IF NOT EXISTS idx_beliefs_evidence     ON beliefs USING GIN (evidence_ids);
CREATE INDEX IF NOT EXISTS idx_beliefs_contradicted ON beliefs USING GIN (contradicted_by);

-- 4. Sessions timeline per project
CREATE INDEX IF NOT EXISTS idx_sessions_project_time ON sessions (project, started_at DESC);

INSERT INTO schema_migrations (name) VALUES ('007_v0.10_pg.sql')
ON CONFLICT (name) DO NOTHING;
