-- ─────────────────────────────────────────────────────────────────
-- Ginapse — ClickHouse + TEI integration
-- Auto-embedding via UDF: app writes text, CH calls TEI, vector stored
--
-- Apply AFTER 001_init_ch.sql:
--   clickhouse-client -u ginapse --password $PW \
--     --query "$(cat migrations/002_tei_udf.sql)"
--
-- Requirements:
--   - ClickHouse 23.4+ (http() function in UDFs)
--   - TEI running at $TEI_URL (default: http://tei:8080)
--   - Replace 'http://tei:8080' below with your TEI endpoint
-- ─────────────────────────────────────────────────────────────────

-- ── TEI embedding UDF ─────────────────────────────────────────────
-- Calls TEI /embed endpoint and returns a single Float32 vector.
-- TEI batches concurrent calls automatically.

CREATE OR REPLACE FUNCTION embed_text AS (text) ->
  (
    WITH
      JSONExtract(
        http(
          'POST',
          'http://tei:8080/embed',
          '{"inputs":["' || replaceAll(replaceAll(text, '\\', '\\\\'), '"', '\\"') || '"],"normalize":true}',
          'Content-Type: application/json'
        ),
        'Array(Array(Float32))'
      ) AS response
    SELECT response[1]  -- TEI returns array of arrays; take first (only) element
  );

-- ── Convenience: embed 4 palace levels at once ────────────────────
-- Fewer round-trips: 1 HTTP call for 4 vectors

CREATE OR REPLACE FUNCTION embed_palace AS (root_text, wing_text, room_text, drawer_text) ->
  (
    WITH
      JSONExtract(
        http(
          'POST',
          'http://tei:8080/embed',
          '{"inputs":["' ||
            replaceAll(replaceAll(root_text,   '\\', '\\\\'), '"', '\\"') || '","' ||
            replaceAll(replaceAll(wing_text,   '\\', '\\\\'), '"', '\\"') || '","' ||
            replaceAll(replaceAll(room_text,   '\\', '\\\\'), '"', '\\"') || '","' ||
            replaceAll(replaceAll(drawer_text, '\\', '\\\\'), '"', '\\"') ||
          '"],"normalize":true}',
          'Content-Type: application/json'
        ),
        'Array(Array(Float32))'
      ) AS vecs
    SELECT vecs
  );

-- ── Materialized views: auto-embed on INSERT ──────────────────────
-- When a new observation is inserted into the observations table,
-- these MVs fire and generate + store the 4 palace-level vectors.
-- The app no longer needs to call IEmbedder — CH handles it.
--
-- NOTE: MVs only fire on new INSERTs, not on ReplacingMergeTree merges.
-- For updates (upserts), the app still needs to call embed explicitly
-- or use the _refresh_vectors procedure below.

CREATE MATERIALIZED VIEW IF NOT EXISTS mv_vectors_root
TO vectors_root AS
SELECT
  id AS obs_id,
  embed_text(
    concat(title, ' | ', type, ' | ', project, ' | ',
           if(topic_key != '', topic_key, ''), ' | ',
           content, ' | ', if(verbatim != '', verbatim, ''))
  ) AS vector
FROM observations
WHERE deleted_at = 0;

CREATE MATERIALIZED VIEW IF NOT EXISTS mv_vectors_wing
TO vectors_wing AS
SELECT
  id AS obs_id,
  embed_text(
    concat('project:', project, ' type:', type, ' scope:', scope)
  ) AS vector
FROM observations
WHERE deleted_at = 0;

CREATE MATERIALIZED VIEW IF NOT EXISTS mv_vectors_room
TO vectors_room AS
SELECT
  id AS obs_id,
  embed_text(
    concat(
      if(room != '', concat('room:', room, ' '), ''),
      if(topic_key != '', concat(topic_key, ' '), ''),
      type, ' ', title
    )
  ) AS vector
FROM observations
WHERE deleted_at = 0;

CREATE MATERIALIZED VIEW IF NOT EXISTS mv_vectors_drawer
TO vectors_drawer AS
SELECT
  id AS obs_id,
  embed_text(
    concat(content, if(verbatim != '', concat('\n\n', verbatim), ''))
  ) AS vector
FROM observations
WHERE deleted_at = 0;

-- ── Refresh procedure: re-embed after update ──────────────────────
-- Run manually when observations are updated (topic_key upserts, etc.)
-- Usage: CALL refresh_vectors('obs-abc123')
--        CALL refresh_vectors(NULL)  -- refresh all (expensive)

CREATE OR REPLACE PROCEDURE refresh_vectors(obs_id Nullable(String))
AS $$
BEGIN
  -- Delete existing vectors
  DELETE FROM vectors_root   WHERE obs_id = {obs_id:String} OR {obs_id:String} IS NULL;
  DELETE FROM vectors_wing   WHERE obs_id = {obs_id:String} OR {obs_id:String} IS NULL;
  DELETE FROM vectors_room   WHERE obs_id = {obs_id:String} OR {obs_id:String} IS NULL;
  DELETE FROM vectors_drawer WHERE obs_id = {obs_id:String} OR {obs_id:String} IS NULL;

  -- Re-insert with fresh embeddings
  INSERT INTO vectors_root
  SELECT id, embed_text(concat(title,' | ',type,' | ',project,' | ',content))
  FROM observations FINAL
  WHERE (id = {obs_id:String} OR {obs_id:String} IS NULL) AND deleted_at = 0;

  INSERT INTO vectors_wing
  SELECT id, embed_text(concat('project:',project,' type:',type,' scope:',scope))
  FROM observations FINAL
  WHERE (id = {obs_id:String} OR {obs_id:String} IS NULL) AND deleted_at = 0;

  INSERT INTO vectors_room
  SELECT id, embed_text(concat(if(room!='',concat('room:',room,' '),''),type,' ',title))
  FROM observations FINAL
  WHERE (id = {obs_id:String} OR {obs_id:String} IS NULL) AND deleted_at = 0;

  INSERT INTO vectors_drawer
  SELECT id, embed_text(concat(content,if(verbatim!='',concat('\n\n',verbatim),'')))
  FROM observations FINAL
  WHERE (id = {obs_id:String} OR {obs_id:String} IS NULL) AND deleted_at = 0;
END;
$$;

-- ── Verify setup ──────────────────────────────────────────────────
-- Run after applying this migration to confirm TEI is reachable:
--
--   SELECT embed_text('test connection to TEI') AS vec_sample;
--
-- Should return a non-empty Array(Float32).
-- If it returns an error, check TEI_URL and TEI health.
