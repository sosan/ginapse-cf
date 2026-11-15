-- ────────────────────────────────────────────────────────────────
-- Ginapse schema — PostgreSQL (self-hosted)
-- Requires: pg_trgm, unaccent extensions
-- Run: psql $DATABASE_URL -f migrations/001_init_pg.sql
-- ────────────────────────────────────────────────────────────────

CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS unaccent;

-- ── Observations ──────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS observations (
  id              TEXT PRIMARY KEY,
  title           TEXT NOT NULL,
  type            TEXT NOT NULL CHECK(type IN (
                    'bugfix','architecture','decision','pattern',
                    'config','discovery','learning','rationale'
                  )),
  content         TEXT NOT NULL,
  verbatim        TEXT,
  topic_key       TEXT,
  scope           TEXT NOT NULL DEFAULT 'project' CHECK(scope IN ('project','personal')),
  project         TEXT NOT NULL,
  room            TEXT,
  session_id      TEXT NOT NULL,
  agent           TEXT,
  prompt_context  TEXT,
  privacy         TEXT NOT NULL DEFAULT 'public' CHECK(privacy IN (
                    'public','local','session','redacted'
                  )),
  content_hash    TEXT NOT NULL,

  -- Decay state
  strength        REAL NOT NULL DEFAULT 1.0,
  access_count    INTEGER NOT NULL DEFAULT 0,
  last_accessed   BIGINT NOT NULL,
  archived_at     BIGINT,

  -- Hygiene
  duplicate_count INTEGER NOT NULL DEFAULT 0,
  revision_count  INTEGER NOT NULL DEFAULT 0,
  last_seen_at    BIGINT,
  deleted_at      BIGINT,

  created_at      BIGINT NOT NULL,
  updated_at      BIGINT NOT NULL
);

-- Full-text search index (tsvector column for performance)
ALTER TABLE observations
  ADD COLUMN IF NOT EXISTS search_vec tsvector
  GENERATED ALWAYS AS (
    to_tsvector('english',
      coalesce(title, '') || ' ' ||
      coalesce(content, '') || ' ' ||
      coalesce(verbatim, '') || ' ' ||
      coalesce(topic_key, '') || ' ' ||
      coalesce(type, '')
    )
  ) STORED;

CREATE INDEX IF NOT EXISTS idx_obs_fts     ON observations USING GIN(search_vec);
CREATE INDEX IF NOT EXISTS idx_obs_trgm    ON observations USING GIN(title gin_trgm_ops);

-- ── Sessions ──────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS sessions (
  id           TEXT PRIMARY KEY,
  project      TEXT NOT NULL,
  agent        TEXT,
  summary      TEXT,
  goal         TEXT,
  discoveries  TEXT,
  accomplished TEXT,
  next_steps   TEXT,
  files        TEXT,
  started_at   BIGINT NOT NULL,
  ended_at     BIGINT
);

-- ── Relations ─────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS relations (
  source_id   TEXT NOT NULL REFERENCES observations(id) ON DELETE CASCADE,
  target_id   TEXT NOT NULL REFERENCES observations(id) ON DELETE CASCADE,
  type        TEXT NOT NULL CHECK(type IN (
                'supersedes','contradicts','extends','related','caused_by','rationale_for'
              )),
  strength    REAL NOT NULL DEFAULT 1.0,
  evidence    TEXT NOT NULL,
  created_at  BIGINT NOT NULL,
  provenance  TEXT NOT NULL DEFAULT 'EXTRACTED' CHECK(provenance IN ('USER','EXTRACTED','INFERRED','AMBIGUOUS')),
  confidence  REAL NOT NULL DEFAULT 1.0,
  extractor   TEXT,
  PRIMARY KEY (source_id, target_id, type)
);

-- ── Search log ────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS search_log (
  id           TEXT PRIMARY KEY,
  query        TEXT NOT NULL,
  project      TEXT NOT NULL,
  result_types JSONB NOT NULL DEFAULT '[]',
  result_count INTEGER NOT NULL,
  created_at   BIGINT NOT NULL
);

-- ── Sync manifest ─────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS sync_manifest (
  node_id      TEXT PRIMARY KEY,
  last_sync_at BIGINT NOT NULL DEFAULT 0,
  obs_count    INTEGER NOT NULL DEFAULT 0,
  checksum     TEXT NOT NULL DEFAULT ''
);

-- ── Eval ──────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS eval_datasets (
  id           TEXT PRIMARY KEY,
  questions    JSONB NOT NULL,
  generated_at BIGINT NOT NULL,
  obs_count    INTEGER NOT NULL,
  embedder     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS eval_results (
  id         TEXT PRIMARY KEY,
  dataset_id TEXT NOT NULL REFERENCES eval_datasets(id) ON DELETE CASCADE,
  strategy   TEXT NOT NULL,
  results    JSONB NOT NULL,
  created_at BIGINT NOT NULL
);

-- ── v0.2 cognitive layer (saliency, semantic dedup) ────────────────

ALTER TABLE observations ADD COLUMN IF NOT EXISTS saliency REAL NOT NULL DEFAULT 0.5;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS pinned BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS relation_degree INTEGER NOT NULL DEFAULT 0;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS contradiction_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS project_centrality REAL NOT NULL DEFAULT 0.0;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS evidence_count INTEGER NOT NULL DEFAULT 1;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS merged_from TEXT;

-- Beliefs table (v0.2)
CREATE TABLE IF NOT EXISTS beliefs (
  id               TEXT PRIMARY KEY,
  project          TEXT NOT NULL,
  statement        TEXT NOT NULL,
  confidence       REAL NOT NULL DEFAULT 0.5,
  evidence_ids     JSONB NOT NULL DEFAULT '[]',
  contradicted_by  JSONB NOT NULL DEFAULT '[]',
  pinned           BOOLEAN NOT NULL DEFAULT false,
  created_at       BIGINT NOT NULL,
  updated_at       BIGINT NOT NULL,
  deleted_at       BIGINT
);
CREATE INDEX IF NOT EXISTS idx_beliefs_project ON beliefs(project, confidence DESC) WHERE deleted_at IS NULL;

-- Working memory log (v0.2)
CREATE TABLE IF NOT EXISTS working_memory_log (
  id           TEXT PRIMARY KEY,
  session_id   TEXT NOT NULL,
  project      TEXT NOT NULL,
  flushed_at   BIGINT NOT NULL,
  staged_count INTEGER NOT NULL DEFAULT 0,
  context_json TEXT
);

-- v0.2 indexes
CREATE INDEX IF NOT EXISTS idx_pinned
  ON observations(project, pinned)
  WHERE pinned = true AND deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_saliency
  ON observations(saliency)
  WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_evidence
  ON observations(evidence_count DESC)
  WHERE deleted_at IS NULL;

-- ── Indexes ───────────────────────────────────────────────────────

-- Topic key upserts
CREATE UNIQUE INDEX IF NOT EXISTS idx_topic_key
  ON observations(topic_key, project, scope)
  WHERE topic_key IS NOT NULL AND deleted_at IS NULL;

-- Rolling dedup window
CREATE INDEX IF NOT EXISTS idx_hash_project
  ON observations(content_hash, project, created_at);

-- Timeline
CREATE INDEX IF NOT EXISTS idx_session_time
  ON observations(session_id, created_at)
  WHERE deleted_at IS NULL;

-- Recent context per project
CREATE INDEX IF NOT EXISTS idx_project_time
  ON observations(project, created_at)
  WHERE deleted_at IS NULL AND archived_at IS NULL;

-- Decay job
CREATE INDEX IF NOT EXISTS idx_strength
  ON observations(strength)
  WHERE archived_at IS NULL AND deleted_at IS NULL;

-- Graph traversal
CREATE INDEX IF NOT EXISTS idx_relations_source ON relations(source_id, strength);
CREATE INDEX IF NOT EXISTS idx_relations_target ON relations(target_id, strength);

-- Preference patterns
CREATE INDEX IF NOT EXISTS idx_search_log_project ON search_log(project, created_at);

-- archivable_observations view (v0.2)
-- An observation is archivable when: low strength AND low saliency AND not pinned AND not archived
DROP VIEW IF EXISTS archivable_observations;
CREATE VIEW archivable_observations AS
  SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed
  FROM observations
  WHERE deleted_at IS NULL AND archived_at IS NULL AND pinned = false
    AND strength < 0.5 AND saliency < 0.3;
