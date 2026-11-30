-- ────────────────────────────────────────────────────────────────
-- Ginapse schema — PostgreSQL (self-hosted)
-- Requires: pg_trgm, unaccent extensions
-- Run: psql -v ON_ERROR_STOP=1 -1 $DATABASE_URL -f migrations/other-engines/postgres.sql
--
-- Single consolidated, IDEMPOTENT schema: safe on fresh installs AND on top
-- of an existing deployment (IF NOT EXISTS / OR REPLACE / conditional
-- rebuilds). It supersedes the old numbered files 001/002/005/006/007/008/009.
--
-- NOTE for pre-v0.5 installs: the one-time provenance backfill of old 005 is
-- deliberately NOT here — its UPDATE overwrites manual edits when re-run, and
-- its `WHERE extractor IS NULL` guard corrupts app-written rows (the app
-- legitimately writes extractor NULL). schema_migrations is the guard.
-- ────────────────────────────────────────────────────────────────

CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS unaccent;

-- FTS config: english stemming + unaccent (accents stop mattering).
-- The dictionary is english_stem, NOT "english".
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_ts_config WHERE cfgname = 'ginapse') THEN
    CREATE TEXT SEARCH CONFIGURATION ginapse (COPY = english);
  END IF;
  ALTER TEXT SEARCH CONFIGURATION ginapse
    ALTER MAPPING FOR hword, hword_part, word WITH unaccent, english_stem;
END $$;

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
  updated_at      BIGINT NOT NULL,

  superseded_by   TEXT
);

-- Full-text search: weights title/topic_key A, content B, verbatim C.
-- `type` is deliberately NOT in the vector (searching "decision" must not
-- match every decision row).
ALTER TABLE observations
  ADD COLUMN IF NOT EXISTS search_vec tsvector
  GENERATED ALWAYS AS (
    setweight(to_tsvector('ginapse', coalesce(title, '')),     'A') ||
    setweight(to_tsvector('ginapse', coalesce(topic_key, '')), 'A') ||
    setweight(to_tsvector('ginapse', coalesce(content, '')),   'B') ||
    setweight(to_tsvector('ginapse', coalesce(verbatim, '')),  'C')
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
  ended_at     BIGINT,
  last_activity BIGINT,
  beliefs_formed TEXT NOT NULL DEFAULT '[]',
  episode_id   TEXT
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

-- ── v0.10+: schema_migrations, CHECK repair, extra indexes ─────────
-- CHECKs are replaced (not just added) so pre-v0.5 installs accept
-- 'rationale' / 'rationale_for'. Idempotent.
CREATE TABLE IF NOT EXISTS schema_migrations (
  name       TEXT PRIMARY KEY,
  applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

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

-- GIN on beliefs JSONB arrays (jsonb_ops supports both ? and @>;
-- jsonb_path_ops is ~2.4x smaller but only @>).
CREATE INDEX IF NOT EXISTS idx_beliefs_evidence     ON beliefs USING GIN (evidence_ids);
CREATE INDEX IF NOT EXISTS idx_beliefs_contradicted ON beliefs USING GIN (contradicted_by);

-- Sessions timeline + search_log retention index (purge by date was a seq
-- scan with only (project, created_at)).
CREATE INDEX IF NOT EXISTS idx_sessions_project_time ON sessions (project, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_search_log_created ON search_log (created_at);
-- Retention purge (3 months, same window as ClickHouse), run from cron:
-- DELETE FROM search_log WHERE created_at < (extract(epoch from now()) * 1000)::bigint - 3 * 31 * 86400 * 1000;

-- Conditional search_vec rebuild for installs whose column still uses
-- 'english': rebuilds ONLY when needed (table filenode is stable on re-run).
DO $$
DECLARE needs_rebuild boolean;
BEGIN
  SELECT NOT EXISTS (
    SELECT 1
    FROM pg_attribute a
    JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
    WHERE a.attrelid = 'observations'::regclass
      AND a.attname = 'search_vec'
      AND a.attgenerated = 's'
      AND pg_get_expr(d.adbin, d.adrelid) LIKE '%ginapse%'
  ) INTO needs_rebuild;
  IF needs_rebuild THEN
    DROP INDEX IF EXISTS idx_obs_fts;
    ALTER TABLE observations DROP COLUMN IF EXISTS search_vec;
    ALTER TABLE observations ADD COLUMN search_vec tsvector
      GENERATED ALWAYS AS (
        setweight(to_tsvector('ginapse', coalesce(title, '')),     'A') ||
        setweight(to_tsvector('ginapse', coalesce(topic_key, '')), 'A') ||
        setweight(to_tsvector('ginapse', coalesce(content, '')),   'B') ||
        setweight(to_tsvector('ginapse', coalesce(verbatim, '')),  'C')
      ) STORED;
    CREATE INDEX idx_obs_fts ON observations USING GIN (search_vec);
    RAISE NOTICE 'search_vec reconstruido con ginapse';
  ELSE
    RAISE NOTICE 'search_vec ya usa ginapse: sin cambios';
  END IF;
END $$;

-- archivable_observations view (v0.3): a pinned, superseded or high-saliency
-- observation is never archivable, even with low strength.
CREATE OR REPLACE VIEW archivable_observations AS
  SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed
  FROM observations
  WHERE deleted_at IS NULL AND archived_at IS NULL
    AND pinned = false AND superseded_by IS NULL
    AND strength < 0.5 AND saliency < 0.3;

INSERT INTO schema_migrations (name) VALUES ('postgres.sql')
ON CONFLICT (name) DO NOTHING;
