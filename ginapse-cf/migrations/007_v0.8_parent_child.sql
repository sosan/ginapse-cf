-- 007_v0.8_parent_child.sql — Fase 12: parent-child chunking with citations.
-- Adds observations.parent_id (chunk → parent document). Nullable; existing
-- rows are unaffected. SQLite/Postgres/D1.
ALTER TABLE observations ADD COLUMN IF NOT EXISTS parent_id TEXT;

INSERT INTO schema_migrations (name) VALUES ('007_v0.8_parent_child.sql')
ON CONFLICT (name) DO NOTHING;
