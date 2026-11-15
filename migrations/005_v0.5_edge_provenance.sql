-- v0.5 — Edge provenance + rationale observations
-- SQLite / D1 migration

-- Add Relation provenance metadata.
ALTER TABLE relations ADD COLUMN provenance TEXT NOT NULL DEFAULT 'EXTRACTED';
ALTER TABLE relations ADD COLUMN confidence REAL NOT NULL DEFAULT 1.0;
ALTER TABLE relations ADD COLUMN extractor TEXT;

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
