-- Migration 008 — v0.11 (PostgreSQL)
-- Run after 007, always with: psql -v ON_ERROR_STOP=1 -1 -f 008_v0.11_pg.sql
-- Idempotent: safe to re-run.
--
-- 1. Safe re-run of 005's provenance backfill. 005's UPDATE has no guard, so
--    re-executing the file overwrites later manual edits of relations
--    (provenance/confidence/extractor). 005 is already published and is NOT
--    edited; this migration re-applies the same mapping with
--    `WHERE extractor IS NULL`, which is idempotent and never touches rows the
--    app (or a human) already classified.
--
-- 2. FTS for Spanish + weights. search_vec was pinned to 'english' and mixed
--    `type` into the vector: Spanish queries ("configuraciones" against
--    "configuración") matched nothing, and searching "decision" matched every
--    decision row via the type token. The new 'ginapse' config copies 'english'
--    (keeps English stemming) and prepends unaccent (so accents stop mattering),
--    and search_vec is rebuilt with weights: title/topic_key A, content B,
--    verbatim C — no type. NOTE: this rewrites the observations table once.
--    The app must query with websearch_to_tsquery('ginapse', ...) — both the Go
--    and TS adapters were updated accordingly.

-- 1. Guarded backfill (idempotent)
UPDATE relations
SET provenance = CASE
  WHEN evidence LIKE 'auto:%' AND strength > 0.90 THEN 'EXTRACTED'
  WHEN evidence LIKE 'auto:%' THEN 'INFERRED'
  WHEN evidence LIKE 'compared:%' THEN 'INFERRED'
  ELSE 'USER' END,
confidence = CASE
  WHEN evidence LIKE 'auto:%' AND strength > 0.90 THEN LEAST(strength, 0.95)
  WHEN evidence LIKE 'auto:%' THEN LEAST(GREATEST(strength, 0.70), 0.89)
  WHEN evidence LIKE 'compared:%' THEN LEAST(GREATEST(strength, 0.70), 0.89)
  ELSE 1.0 END,
extractor = CASE
  WHEN evidence LIKE 'auto:%' THEN 'auto-similarity'
  WHEN evidence LIKE 'compared:%' THEN 'compare'
  ELSE 'manual' END
WHERE extractor IS NULL;

-- 2. FTS config: english stemming + unaccent
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_ts_config WHERE cfgname = 'ginapse') THEN
    CREATE TEXT SEARCH CONFIGURATION ginapse (COPY = english);
  END IF;
END $$;
ALTER TEXT SEARCH CONFIGURATION ginapse
  ALTER MAPPING FOR hword, hword_part, word WITH unaccent, english;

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

INSERT INTO schema_migrations (name) VALUES ('008_v0.11_pg.sql')
ON CONFLICT (name) DO NOTHING;
