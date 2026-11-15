-- ─────────────────────────────────────────────────────────────────
-- Ginapse schema — compatible with D1 (Cloudflare) and SQLite local
-- ─────────────────────────────────────────────────────────────────

-- ─────────────────────────────────────────────────────────────────
-- Observations — core memory unit
-- ─────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS observations (
  id              TEXT PRIMARY KEY,
  title           TEXT NOT NULL,
  type            TEXT NOT NULL CHECK(type IN (
                    'bugfix','architecture','decision','pattern',
                    'config','discovery','learning','rationale'
                  )),
  content         TEXT NOT NULL,      -- agent-curated summary (Ginapse layer)
  verbatim        TEXT,               -- raw original output (MemPalace layer)
  topic_key       TEXT,               -- "architecture/auth-model"
  scope           TEXT NOT NULL DEFAULT 'project' CHECK(scope IN ('project','personal')),
  project         TEXT NOT NULL,      -- wing
  room            TEXT,               -- topic_key family (architecture/*, bug/*, ...)
  session_id      TEXT NOT NULL,
  agent           TEXT,
  prompt_context  TEXT,
  privacy         TEXT NOT NULL DEFAULT 'public' CHECK(privacy IN (
                    'public','local','session','redacted'
                  )),
  content_hash    TEXT NOT NULL,

  -- Decay state (Ebbinghaus forgetting curve)
  strength        REAL NOT NULL DEFAULT 1.0,
  access_count    INTEGER NOT NULL DEFAULT 0,
  last_accessed   INTEGER NOT NULL,
  archived_at     INTEGER,            -- archived ≠ deleted, still retrievable explicitly

  -- v0.3 — Belief consolidation
  superseded_by   TEXT,               -- belief_id that consolidates this observation

  -- Hygiene
  duplicate_count INTEGER NOT NULL DEFAULT 0,
  revision_count  INTEGER NOT NULL DEFAULT 0,
  last_seen_at    INTEGER,
  deleted_at      INTEGER,            -- soft delete

  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL
);

-- ─────────────────────────────────────────────────────────────────
-- FTS5 — full-text search over all searchable fields
-- (Ginapse original + verbatim from MemPalace)
-- ─────────────────────────────────────────────────────────────────

CREATE VIRTUAL TABLE IF NOT EXISTS observations_fts USING fts5(
  title,
  content,
  verbatim,
  topic_key,
  type,
  room,
  content='observations',
  content_rowid='rowid',
  tokenize='unicode61'
);

-- Triggers to keep FTS in sync
CREATE TRIGGER IF NOT EXISTS obs_fts_insert AFTER INSERT ON observations BEGIN
  INSERT INTO observations_fts(rowid, title, content, verbatim, topic_key, type, room)
  VALUES (new.rowid, new.title, new.content, new.verbatim, new.topic_key, new.type, new.room);
END;

CREATE TRIGGER IF NOT EXISTS obs_fts_delete AFTER DELETE ON observations BEGIN
  INSERT INTO observations_fts(observations_fts, rowid, title, content, verbatim, topic_key, type, room)
  VALUES ('delete', old.rowid, old.title, old.content, old.verbatim, old.topic_key, old.type, old.room);
END;

CREATE TRIGGER IF NOT EXISTS obs_fts_update AFTER UPDATE ON observations BEGIN
  INSERT INTO observations_fts(observations_fts, rowid, title, content, verbatim, topic_key, type, room)
  VALUES ('delete', old.rowid, old.title, old.content, old.verbatim, old.topic_key, old.type, old.room);
  INSERT INTO observations_fts(rowid, title, content, verbatim, topic_key, type, room)
  VALUES (new.rowid, new.title, new.content, new.verbatim, new.topic_key, new.type, new.room);
END;

-- ─────────────────────────────────────────────────────────────────
-- Sessions — lifecycle tracking
-- ─────────────────────────────────────────────────────────────────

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
  started_at   INTEGER NOT NULL,
  ended_at     INTEGER,
  -- v0.3 episodic backbone
  beliefs_formed TEXT NOT NULL DEFAULT '[]',
  episode_id    TEXT
);

-- ─────────────────────────────────────────────────────────────────
-- Relations — graph layer between observations
-- ─────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS relations (
  source_id   TEXT NOT NULL REFERENCES observations(id),
  target_id   TEXT NOT NULL REFERENCES observations(id),
  type        TEXT NOT NULL CHECK(type IN (
                'supersedes','contradicts','extends','related','caused_by','rationale_for'
              )),
  strength    REAL NOT NULL DEFAULT 1.0,  -- decays independently
  evidence    TEXT NOT NULL,
  created_at  INTEGER NOT NULL,
  provenance  TEXT NOT NULL DEFAULT 'EXTRACTED' CHECK(provenance IN ('USER','EXTRACTED','INFERRED','AMBIGUOUS')),
  confidence  REAL NOT NULL DEFAULT 1.0,
  extractor   TEXT,
  PRIMARY KEY (source_id, target_id, type)
);

-- ─────────────────────────────────────────────────────────────────
-- Search log — for preference pattern extraction (MemPalace hybrid v4)
-- ─────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS search_log (
  id           TEXT PRIMARY KEY,
  query        TEXT NOT NULL,
  project      TEXT NOT NULL,
  result_types TEXT NOT NULL,   -- JSON array of ObsType
  result_count INTEGER NOT NULL,
  created_at   INTEGER NOT NULL
);

-- ─────────────────────────────────────────────────────────────────
-- Sync manifest — one row per node (local or cloud instance)
-- ─────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS sync_manifest (
  node_id      TEXT PRIMARY KEY,
  last_sync_at INTEGER NOT NULL DEFAULT 0,
  obs_count    INTEGER NOT NULL DEFAULT 0,
  checksum     TEXT NOT NULL DEFAULT ''
);

-- ─────────────────────────────────────────────────────────────────
-- Eval datasets — stored for reproducibility
-- ─────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS eval_datasets (
  id           TEXT PRIMARY KEY,
  questions    TEXT NOT NULL,   -- JSON
  generated_at INTEGER NOT NULL,
  obs_count    INTEGER NOT NULL,
  embedder     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS eval_results (
  id           TEXT PRIMARY KEY,
  dataset_id   TEXT NOT NULL REFERENCES eval_datasets(id),
  strategy     TEXT NOT NULL,
  results      TEXT NOT NULL,   -- JSON EvalResult
  created_at   INTEGER NOT NULL
);

-- ─────────────────────────────────────────────────────────────────
-- Indexes — performance critical paths
-- ─────────────────────────────────────────────────────────────────

-- Topic key upserts (mem_save deduplication)
CREATE UNIQUE INDEX IF NOT EXISTS idx_topic_key
  ON observations(topic_key, project, scope)
  WHERE topic_key IS NOT NULL AND deleted_at IS NULL;

-- Rolling window deduplication by hash
CREATE INDEX IF NOT EXISTS idx_hash_project
  ON observations(content_hash, project, created_at);

-- mem_timeline: chronological within session
CREATE INDEX IF NOT EXISTS idx_session_time
  ON observations(session_id, created_at)
  WHERE deleted_at IS NULL;

-- mem_context: recent observations per project
CREATE INDEX IF NOT EXISTS idx_project_time
  ON observations(project, created_at)
  WHERE deleted_at IS NULL AND archived_at IS NULL;

-- Decay job: find weak observations efficiently
CREATE INDEX IF NOT EXISTS idx_strength
  ON observations(strength, archived_at, deleted_at);

-- Relations graph traversal
CREATE INDEX IF NOT EXISTS idx_relations_source
  ON relations(source_id, strength);
CREATE INDEX IF NOT EXISTS idx_relations_target
  ON relations(target_id, strength);

-- Preference patterns
CREATE INDEX IF NOT EXISTS idx_search_log_project
  ON search_log(project, created_at);

-- ─────────────────────────────────────────────────────────────────
-- Beliefs table (v0.3) — stable conclusions from observation clusters
-- ─────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS beliefs (
  id               TEXT PRIMARY KEY,
  project          TEXT NOT NULL,
  statement        TEXT NOT NULL,
  confidence       REAL NOT NULL DEFAULT 0.5,
  evidence_ids     TEXT NOT NULL DEFAULT '[]',
  contradicted_by  TEXT NOT NULL DEFAULT '[]',
  pinned          INTEGER NOT NULL DEFAULT 0,
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL,
  deleted_at       INTEGER
);

CREATE INDEX IF NOT EXISTS idx_beliefs_project
  ON beliefs(project, confidence DESC) WHERE deleted_at IS NULL;

-- archivable_observations view (v0.3) — superseded_by now considered
DROP VIEW IF EXISTS archivable_observations;
CREATE VIEW archivable_observations AS
  SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed
  FROM observations
  WHERE deleted_at IS NULL AND archived_at IS NULL
    AND pinned = 0 AND superseded_by IS NULL
    AND strength < 0.5 AND saliency < 0.3;
