-- v0.5 — Edge provenance + rationale observations
-- Postgres migration

ALTER TABLE relations ADD COLUMN IF NOT EXISTS provenance TEXT NOT NULL DEFAULT 'EXTRACTED';
ALTER TABLE relations ADD COLUMN IF NOT EXISTS confidence REAL NOT NULL DEFAULT 1.0;
ALTER TABLE relations ADD COLUMN IF NOT EXISTS extractor TEXT;

UPDATE relations
SET provenance = CASE
  WHEN evidence LIKE 'auto:%' AND strength > 0.90 THEN 'EXTRACTED'
  WHEN evidence LIKE 'auto:%' THEN 'INFERRED'
  WHEN evidence LIKE 'compared:%' THEN 'INFERRED'
  ELSE 'USER'
END,
confidence = CASE
  WHEN evidence LIKE 'auto:%' AND strength > 0.90 THEN LEAST(strength, 0.95)
  WHEN evidence LIKE 'auto:%' THEN LEAST(GREATEST(strength, 0.70), 0.89)
  WHEN evidence LIKE 'compared:%' THEN LEAST(GREATEST(strength, 0.70), 0.89)
  ELSE 1.0
END,
extractor = CASE
  WHEN evidence LIKE 'auto:%' THEN 'auto-similarity'
  WHEN evidence LIKE 'compared:%' THEN 'compare'
  ELSE 'manual'
END;

-- Existing CHECK constraints for relation/observation type are not rewritten here.
-- Fresh schemas include rationale_for and rationale; existing installs rely on application/type-level validation.
