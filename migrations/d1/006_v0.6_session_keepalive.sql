-- v0.6 — Session keep-alive
-- D1-compatible copy: D1 does not support ALTER TABLE ... ADD COLUMN IF NOT EXISTS,
-- so the IF NOT EXISTS clause is dropped. Safe for a fresh D1 database.

-- Add last_activity column to sessions (tracks last keep-alive ping)
ALTER TABLE sessions ADD COLUMN last_activity INTEGER;
