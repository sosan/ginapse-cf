-- v0.6 — Session keep-alive
-- SQLite / D1 migration

-- Add last_activity column to sessions (tracks last keep-alive ping)
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS last_activity INTEGER;
