-- v0.6 — Session keep-alive
-- ClickHouse migration

ALTER TABLE sessions ADD COLUMN IF NOT EXISTS last_activity Int64;
