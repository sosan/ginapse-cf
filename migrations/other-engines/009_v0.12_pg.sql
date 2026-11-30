-- Migration 009 — v0.12 search_log retention index (PostgreSQL)
-- Run after 008, always with: psql -v ON_ERROR_STOP=1 -1 -f 009_v0.12_pg.sql
-- Idempotent.
--
-- ClickHouse expires search_log after 3 months (TTL, ttl_only_drop_parts).
-- PG grew forever, and purging by date seq-scanned: the only index was
-- (project, created_at), useless for a global `created_at < X` (verified on
-- PG 16.15 with 300k rows: Parallel Seq Scan -> Index Only Scan with this
-- index). The purge itself is left commented: run it from cron, not here.

CREATE INDEX IF NOT EXISTS idx_search_log_created ON search_log (created_at);

-- Retention purge (3 months, same window as ClickHouse), run from cron:
-- DELETE FROM search_log WHERE created_at < (extract(epoch from now()) * 1000)::bigint - 3 * 31 * 86400 * 1000;

INSERT INTO schema_migrations (name) VALUES ('009_v0.12_pg.sql')
ON CONFLICT (name) DO NOTHING;
