-- ────────────────────────────────────────────────────────────────
-- Ginapse schema — DuckDB (embedded, in-process OLAP backend)
-- Run: the ginapse-go binary applies this automatically on startup
-- (GINAPSE_BACKEND=duckdb), or manually:
--   duckdb ginapse.duckdb < migrations/other-engines/duckdb.sql
--
-- Single consolidated, IDEMPOTENT schema: safe on fresh installs AND on top
-- of an existing deployment (IF NOT EXISTS / OR REPLACE / conditional adds).
-- It supersedes the old numbered files 001/002/005/006/007/008/009.
--
-- DuckDB dialect notes vs postgres.sql:
--   - no extensions (pg_trgm/unaccent/tsvector): FTS is done in Go with
--     tokenized LIKE matching (see go/internal/duckdb Search)
--   - JSONB columns are TEXT holding JSON strings
--   - no partial indexes, no GIN, no FK ON DELETE CASCADE
--   - vectors live in-table as DOUBLE[] (list_cosine_similarity)
-- ────────────────────────────────────────────────────────────────

-- ── Observations ──────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS observations (
  id              TEXT PRIMARY KEY,
  title           TEXT NOT NULL,
  type            TEXT NOT NULL CHECK(type IN (
                    'bugfix','architecture','decision','pattern',
                    'config','discovery','learning','rationale','episode'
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
  strength        DOUBLE NOT NULL DEFAULT 1.0,
  access_count    INTEGER NOT NULL DEFAULT 0,
  last_accessed   BIGINT NOT NULL,
  archived_at     BIGINT,

  -- Hygiene
  duplicate_count INTEGER NOT NULL DEFAULT 0,
  revision_count  INTEGER NOT NULL DEFAULT 0,
  last_seen_at    BIGINT,
  deleted_at      BIGINT,

  created_at      BIGINT NOT NULL,
  updated_at      BIGINT NOT NULL,

  superseded_by   TEXT,
  parent_id       TEXT,

  -- v0.2 cognitive layer (inline here; ALTER IF NOT EXISTS below keeps
  -- pre-existing installs upgradeable)
  saliency            DOUBLE NOT NULL DEFAULT 0.5,
  pinned              BOOLEAN NOT NULL DEFAULT false,
  relation_degree     INTEGER NOT NULL DEFAULT 0,
  contradiction_count INTEGER NOT NULL DEFAULT 0,
  project_centrality  DOUBLE NOT NULL DEFAULT 0.0,
  evidence_count      INTEGER NOT NULL DEFAULT 1,
  merged_from         TEXT
);

ALTER TABLE observations ADD COLUMN IF NOT EXISTS saliency DOUBLE;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS pinned BOOLEAN;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS relation_degree INTEGER;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS contradiction_count INTEGER;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS project_centrality DOUBLE;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS evidence_count INTEGER;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS merged_from TEXT;
ALTER TABLE observations ADD COLUMN IF NOT EXISTS parent_id TEXT;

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
  ended_at     BIGINT,
  last_activity BIGINT,
  beliefs_formed TEXT NOT NULL DEFAULT '[]',
  episode_id   TEXT
);

-- ── Relations ─────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS relations (
  source_id   TEXT NOT NULL,
  target_id   TEXT NOT NULL,
  type        TEXT NOT NULL CHECK(type IN (
                'supersedes','contradicts','extends','related','caused_by','rationale_for'
              )),
  strength    DOUBLE NOT NULL DEFAULT 1.0,
  evidence    TEXT NOT NULL,
  created_at  BIGINT NOT NULL,
  provenance  TEXT NOT NULL DEFAULT 'EXTRACTED' CHECK(provenance IN ('USER','EXTRACTED','INFERRED','AMBIGUOUS')),
  confidence  DOUBLE NOT NULL DEFAULT 1.0,
  extractor   TEXT,
  PRIMARY KEY (source_id, target_id, type)
);

-- ── Search log ────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS search_log (
  id           TEXT PRIMARY KEY,
  query        TEXT NOT NULL,
  project      TEXT NOT NULL,
  result_types TEXT NOT NULL DEFAULT '[]',  -- JSON array as text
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
  questions    TEXT NOT NULL,  -- JSON array as text
  generated_at BIGINT NOT NULL,
  obs_count    INTEGER NOT NULL,
  embedder     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS eval_results (
  id         TEXT PRIMARY KEY,
  dataset_id TEXT NOT NULL,
  strategy   TEXT NOT NULL,
  results    TEXT NOT NULL,    -- JSON as text
  created_at BIGINT NOT NULL
);

-- ── Beliefs (v0.2) ─────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS beliefs (
  id               TEXT PRIMARY KEY,
  project          TEXT NOT NULL,
  statement        TEXT NOT NULL,
  confidence       DOUBLE NOT NULL DEFAULT 0.5,
  evidence_ids     TEXT NOT NULL DEFAULT '[]',   -- JSON array as text
  contradicted_by  TEXT NOT NULL DEFAULT '[]',   -- JSON array as text
  pinned           BOOLEAN NOT NULL DEFAULT false,
  created_at       BIGINT NOT NULL,
  updated_at       BIGINT NOT NULL,
  deleted_at       BIGINT
);

-- ── Working memory log (v0.2) ─────────────────────────────────────

CREATE TABLE IF NOT EXISTS working_memory_log (
  id           TEXT PRIMARY KEY,
  session_id   TEXT NOT NULL,
  project      TEXT NOT NULL,
  flushed_at   BIGINT NOT NULL,
  staged_count INTEGER NOT NULL DEFAULT 0,
  context_json TEXT
);

-- ── Vectors (palace levels as DOUBLE[]; cosine via list_cosine_similarity) ──

CREATE TABLE IF NOT EXISTS vectors (
  obs_id TEXT NOT NULL,
  level  TEXT NOT NULL CHECK(level IN ('root','wing','room','drawer')),
  vec    DOUBLE[] NOT NULL,
  PRIMARY KEY (obs_id, level)
);

CREATE TABLE IF NOT EXISTS vector_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

-- ── Indexes (no partial indexes in DuckDB) ────────────────────────

-- Topic key upserts. NOTE: DuckDB has no partial indexes, so this cannot be
-- UNIQUE (a soft-deleted row would still block re-creating the same key).
-- Upsert semantics live in the app (FindByTopicKey before Save); this index
-- only speeds the lookup.
CREATE INDEX IF NOT EXISTS idx_topic_key
  ON observations(topic_key, project, scope);

-- Rolling dedup window
CREATE INDEX IF NOT EXISTS idx_hash_project
  ON observations(content_hash, project, created_at);

-- Timeline
CREATE INDEX IF NOT EXISTS idx_session_time ON observations(session_id, created_at);

-- Recent context per project
CREATE INDEX IF NOT EXISTS idx_project_time ON observations(project, created_at);

-- Decay job
CREATE INDEX IF NOT EXISTS idx_strength ON observations(strength);

-- Graph traversal
CREATE INDEX IF NOT EXISTS idx_relations_source ON relations(source_id, strength);
CREATE INDEX IF NOT EXISTS idx_relations_target ON relations(target_id, strength);

-- Preference patterns
CREATE INDEX IF NOT EXISTS idx_search_log_project ON search_log(project, created_at);
CREATE INDEX IF NOT EXISTS idx_search_log_created ON search_log(created_at);

CREATE INDEX IF NOT EXISTS idx_beliefs_project ON beliefs(project, confidence);
CREATE INDEX IF NOT EXISTS idx_sessions_project_time ON sessions(project, started_at);
CREATE INDEX IF NOT EXISTS idx_obs_pinned ON observations(project, pinned);
CREATE INDEX IF NOT EXISTS idx_obs_saliency ON observations(saliency);
CREATE INDEX IF NOT EXISTS idx_obs_evidence ON observations(evidence_count);

-- Fase 12/25 — nuevas features: parent-child (citas), filtros de metadatos
-- (room/agent/privacy en Search), reemplazos atómicos (superseded_by).
-- DuckDB no tiene partial indexes: índices completos sobre la columna.
CREATE INDEX IF NOT EXISTS idx_obs_parent ON observations(parent_id);
CREATE INDEX IF NOT EXISTS idx_obs_room_project ON observations(room, project);
CREATE INDEX IF NOT EXISTS idx_obs_agent_project ON observations(agent, project);
CREATE INDEX IF NOT EXISTS idx_obs_privacy ON observations(privacy);
CREATE INDEX IF NOT EXISTS idx_obs_superseded ON observations(superseded_by);
CREATE INDEX IF NOT EXISTS idx_relations_type ON relations(type, strength);

-- ── schema_migrations ─────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS schema_migrations (
  name       TEXT PRIMARY KEY,
  applied_at TIMESTAMP NOT NULL DEFAULT now()
);

INSERT INTO schema_migrations (name) VALUES ('duckdb.sql')
ON CONFLICT (name) DO NOTHING;

-- archivable_observations view (v0.3): a pinned, superseded or high-saliency
-- observation is never archivable, even with low strength.
CREATE OR REPLACE VIEW archivable_observations AS
  SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed
  FROM observations
  WHERE deleted_at IS NULL AND archived_at IS NULL
    AND pinned = false AND superseded_by IS NULL
    AND strength < 0.5 AND saliency < 0.3;
