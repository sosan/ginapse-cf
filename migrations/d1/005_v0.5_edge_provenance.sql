-- v0.5 — Edge provenance + rationale observations
-- D1-compatible copy: the base schema in 001_init.sql ALREADY defines
-- relations.provenance, relations.confidence, and relations.extractor
-- (001_init.sql is already v0.5+). Those ADD COLUMN statements would
-- duplicate and fail on D1 ("duplicate column name"), so they are omitted.
-- (The original migrations/005_v0.5_edge_provenance.sql keeps the full form
-- for better-sqlite3, which tolerates ADD COLUMN IF NOT EXISTS.)
-- Only the idempotent backfill UPDATE remains.

-- Backfill existing auto-similarity relations conservatively.
UPDATE relations
SET provenance = CASE
  WHEN evidence LIKE 'auto:%' AND strength > 0.90 THEN 'EXTRACTED'
  WHEN evidence LIKE 'auto:%' THEN 'INFERRED'
  WHEN evidence LIKE 'compared:%' THEN 'INFERRED'
  ELSE 'USER'
END,
confidence = CASE
  WHEN evidence LIKE 'auto:%' AND strength > 0.90 THEN MIN(strength, 0.95)
  WHEN evidence LIKE 'auto:%' THEN MIN(MAX(strength, 0.70), 0.89)
  WHEN evidence LIKE 'compared:%' THEN MIN(MAX(strength, 0.70), 0.89)
  ELSE 1.0
END,
extractor = CASE
  WHEN evidence LIKE 'auto:%' THEN 'auto-similarity'
  WHEN evidence LIKE 'compared:%' THEN 'compare'
  ELSE 'manual'
END;

-- Note: SQLite cannot alter CHECK constraints in-place. Fresh schemas include:
-- - observations.type = 'rationale'
-- - relations.type = 'rationale_for'
-- Existing DBs should enforce the expanded enum at application/type level.
