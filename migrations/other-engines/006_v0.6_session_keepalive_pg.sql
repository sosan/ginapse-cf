-- v0.6 — Session keep-alive
-- PostgreSQL migration

ALTER TABLE sessions ADD COLUMN IF NOT EXISTS last_activity BIGINT;
