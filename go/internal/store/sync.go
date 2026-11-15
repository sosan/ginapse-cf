// Package store — sync_manifest persistence (src/sync/index.ts state).
//
// The sync_manifest table already exists in the shared migrations schema;
// these helpers are the Go equivalent of SyncableStore's _getLastSyncAt /
// _setLastSyncAt, with one deliberate improvement: the node_id is generated
// once and REUSED (TS regenerates a random node every CLI run, so its
// last_sync_at was always 0 — every push re-exported everything). See
// syncpkg docs.
package store

import (
	"database/sql"
)

// GetSyncState — last_sync_at recorded for nodeID (0 if unknown node).
func (s *Store) GetSyncState(nodeID string) (int64, error) {
	var last int64
	err := s.db.QueryRow(
		"SELECT last_sync_at FROM sync_manifest WHERE node_id = ?", nodeID,
	).Scan(&last)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return last, nil
}

// SaveSyncState — upsert the node's manifest row (TS INSERT OR REPLACE).
func (s *Store) SaveSyncState(nodeID string, lastSyncAt, obsCount int64, checksum string) error {
	_, err := s.db.Exec(`
		INSERT INTO sync_manifest (node_id, last_sync_at, obs_count, checksum)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(node_id) DO UPDATE SET
			last_sync_at = excluded.last_sync_at,
			obs_count = excluded.obs_count,
			checksum = excluded.checksum
	`, nodeID, lastSyncAt, obsCount, checksum)
	return err
}

// nodeIDMarker — reserved sync_manifest row that persists the local node's
// identity (the real id lives in the checksum column of this marker row;
// last_sync_at/obs_count unused). Nothing else reads this key, and the row
// never leaves the machine, so it cannot collide with peer node ids.
const nodeIDMarker = "__node_id__"

// LoadNodeID — the persisted local node identity ("" if never generated).
func (s *Store) LoadNodeID() (string, error) {
	var id string
	err := s.db.QueryRow(
		"SELECT checksum FROM sync_manifest WHERE node_id = ?", nodeIDMarker,
	).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// SaveNodeID — persist the local node identity once (idempotent).
func (s *Store) SaveNodeID(id string) error {
	_, err := s.db.Exec(`
		INSERT INTO sync_manifest (node_id, last_sync_at, obs_count, checksum)
		VALUES (?, 0, 0, ?)
		ON CONFLICT(node_id) DO NOTHING
	`, nodeIDMarker, id)
	return err
}
