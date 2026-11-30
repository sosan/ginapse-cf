-- 003_v0.9_ch.sql — ClickHouse: align weak_observations with the PG/SQLite
-- archivable_observations view (v0.3 predicate).
--
-- A pinned or high-saliency observation must never be a decay candidate even
-- when its strength is low. Previously the CH view filtered only on
-- strength < 0.5, so pinned=1 / saliency>=0.3 rows leaked into GetWeak.
--
-- Run with: clickhouse-client --database ginapse --multiquery < 003_v0.9_ch.sql
--
-- CREATE OR REPLACE VIEW is atomic and, on CH >= 26, also replaces an old
-- MATERIALIZED VIEW of the same name (verified on chDB 26.11; on older
-- versions DROP VIEW of a MV may error — then run
--   DROP MATERIALIZED VIEW IF EXISTS weak_observations;
-- first).

CREATE OR REPLACE VIEW weak_observations AS
SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed, archived_at
FROM observations FINAL
WHERE deleted_at = 0 AND archived_at = 0 AND pinned = 0
  AND superseded_by = '' AND strength < 0.5 AND saliency < 0.3;
