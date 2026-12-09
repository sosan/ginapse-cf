// Package store — session_ext (Fase 4 lifecycle extension).
//
// The TS local server runs only migrations/001_init.sql, so its sessions
// table has no last_activity / compressed_blob / archived_at columns —
// touchSession and compaction's updateSession({archived_at, ...}) throw
// "no such column" there (latent, never exercised bugs). The Go binary
// implements the same v0.6 lifecycle features against a COMPLEMENTARY
// table created at runtime by the production wiring only — never part of
// SchemaSQL, so `make schema-check` and fixture-mode stay untouched.
package store

import (
	"database/sql"
	"errors"
	"fmt"
)

const sessionExtSQL = `
CREATE TABLE IF NOT EXISTS session_ext (
  session_id      TEXT PRIMARY KEY REFERENCES sessions(id),
  last_activity   INTEGER,
  compressed_blob TEXT,
  archived_at     INTEGER
);`

// EnsureSessionExt creates the complementary session_ext table (idempotent).
// Called by the production wiring (cmd/ginapse buildProdCore); fixture-mode
// never calls it, keeping the parity harness byte-identical to TS.
func (s *Store) EnsureSessionExt() error {
	if _, err := s.db.Exec(sessionExtSQL); err != nil {
		return fmt.Errorf("ensure session_ext: %w", err)
	}
	return nil
}

// TouchSession upserts last_activity into session_ext and reports whether
// the session exists (TS touchSession semantics: UPDATE → rows affected;
// unknown session → false, nothing written).
func (s *Store) TouchSession(id string, lastActivity int64) (bool, error) {
	if err := s.EnsureSessionExt(); err != nil {
		return false, err
	}
	var one int64
	err := s.db.QueryRow("SELECT 1 FROM sessions WHERE id = ?", id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = s.db.Exec(`
		INSERT INTO session_ext (session_id, last_activity) VALUES (?, ?)
		ON CONFLICT(session_id) DO UPDATE SET last_activity = excluded.last_activity`,
		id, lastActivity)
	if err != nil {
		return false, err
	}
	return true, nil
}

// MarkSessionCompressed records compaction output (archived_at +
// compressed_blob) in session_ext — where the TS local latent bug wrote to
// nonexistent sessions columns.
func (s *Store) MarkSessionCompressed(id string, blob string, archivedAt int64) error {
	if err := s.EnsureSessionExt(); err != nil {
		return err
	}
	_, err := s.db.Exec(`
		INSERT INTO session_ext (session_id, compressed_blob, archived_at) VALUES (?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
		  compressed_blob = excluded.compressed_blob,
		  archived_at     = excluded.archived_at`,
		id, blob, archivedAt)
	return err
}

// EnsureProdSchema repairs the pieces of 001_init.sql that reference columns
// the local table definition lacks: `archivable_observations` selects
// saliency/pinned FROM observations, but observations has neither column —
// CREATE VIEW succeeds lazily in SQLite and every SELECT against it fails
// ("no such column: saliency"), which is exactly what TS local does
// (runDecayJob → getWeak → the broken view). Never exercised by the parity
// fixtures (getWeak is not an MCP surface), so fixture-mode stays untouched.
//
// Prod wiring only: appends the missing columns (ALTER appends → `SELECT *`
// stays order-compatible thanks to the by-name obsScanner) and recreates the
// view with the same definition, now valid.
func (s *Store) EnsureProdSchema() error {
	adds := []struct{ col, ddl string }{
		{"pinned", "ALTER TABLE observations ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0"},
		{"saliency", "ALTER TABLE observations ADD COLUMN saliency REAL NOT NULL DEFAULT 0.5"},
		// v0.5 cognitive architecture (topology / enrichment).
		{"relation_degree", "ALTER TABLE observations ADD COLUMN relation_degree INTEGER NOT NULL DEFAULT 0"},
		{"contradiction_count", "ALTER TABLE observations ADD COLUMN contradiction_count INTEGER NOT NULL DEFAULT 0"},
		{"project_centrality", "ALTER TABLE observations ADD COLUMN project_centrality REAL NOT NULL DEFAULT 0"},
		{"evidence_count", "ALTER TABLE observations ADD COLUMN evidence_count INTEGER NOT NULL DEFAULT 0"},
		// Fase 12 — parent-child chunking.
		{"parent_id", "ALTER TABLE observations ADD COLUMN parent_id TEXT"},
	}
	for _, a := range adds {
		var one int64
		err := s.db.QueryRow("SELECT 1 FROM pragma_table_info('observations') WHERE name = ?", a.col).Scan(&one)
		if err == nil {
			continue // column already present
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("prod schema check %s: %w", a.col, err)
		}
		if _, err := s.db.Exec(a.ddl); err != nil {
			return fmt.Errorf("prod schema add %s: %w", a.col, err)
		}
	}

	// Recreate the (previously broken) v0.3 view with the identical definition.
	if _, err := s.db.Exec(`
DROP VIEW IF EXISTS archivable_observations;
CREATE VIEW archivable_observations AS
  SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed
  FROM observations
  WHERE deleted_at IS NULL AND archived_at IS NULL
    AND pinned = 0 AND superseded_by IS NULL
    AND strength < 0.5 AND saliency < 0.3;`); err != nil {
		return fmt.Errorf("prod schema view: %w", err)
	}
	return nil
}
