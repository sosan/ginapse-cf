-- Migration 008 — v0.11 FTS (PostgreSQL)
-- Run after 007, always with: psql -v ON_ERROR_STOP=1 -1 -f 008_v0.11_pg.sql
-- Idempotent: the observations table is rebuilt ONLY if search_vec does not
-- already use the 'ginapse' config (verified on PG 16.15: 1st run changes the
-- filenode, 2nd run does not).
--
-- search_vec was pinned to 'english' and mixed `type` into the vector:
-- Spanish queries ("configuraciones" against "configuración") matched nothing,
-- and searching "decision" matched every decision row via the type token.
-- The new 'ginapse' config copies 'english' (keeps English stemming) and
-- prepends unaccent (accents stop mattering), and search_vec is rebuilt with
-- weights: title/topic_key A, content B, verbatim C — no type.
-- NOTE: the first run rewrites the observations table once (exclusive lock).
-- The app must query with websearch_to_tsquery('ginapse', ...) — both the Go
-- and TS adapters were updated accordingly.
--
-- The dictionary is english_stem, NOT "english" (ALTER MAPPING ... WITH
-- unaccent, english aborts with: text search dictionary "english" does not
-- exist).
--
-- Deliberately NOT included: a re-run of 005's provenance UPDATE. Its
-- `WHERE extractor IS NULL` guard corrupts rows the app writes with extractor
-- NULL and explicit provenance (verified: AMBIGUOUS/0.42/NULL became
-- USER/1.0/manual). The real risk is re-running 005 by hand; schema_migrations
-- (007) covers that for a proper runner.

DO $$
DECLARE needs_rebuild boolean;
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_ts_config WHERE cfgname = 'ginapse') THEN
    CREATE TEXT SEARCH CONFIGURATION ginapse (COPY = english);
  END IF;
  ALTER TEXT SEARCH CONFIGURATION ginapse
    ALTER MAPPING FOR hword, hword_part, word WITH unaccent, english_stem;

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

INSERT INTO schema_migrations (name) VALUES ('008_v0.11_pg.sql')
ON CONFLICT (name) DO NOTHING;
