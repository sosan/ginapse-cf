// Package syncpkg — port of src/sync/index.ts (SyncableStore + SyncClient).
//
// Bidirectional sync between a local SQLite node and a cloud peer. The wire
// contract is the SyncChunk JSON shape, compatible with the frozen TS
// nodes: observation/relation/decay_state fields come from core's shared
// snake_case JSON tags, so a TS cloud server can consume a Go push and vice
// versa.
//
// Deliberate deviation (documented): node_id is generated once and
// persisted (store marker row). TS regenerates `node_XXXXXX` on every CLI
// run, which made its last_sync_at lookup always miss (fresh id → row not
// found) — every push re-exported the full history and the manifest table
// accumulated orphan rows. Reusing the id restores the since-based
// incremental export the schema was designed for. Interop is unaffected:
// node_id is an opaque string to peers.
package syncpkg

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"ginapse-go/internal/core"
)

// maxChunkObs — TS exportChunk getAll({limit: 5000}).
const maxChunkObs = 5000

// checksumLimit — TS .digest('hex').slice(0, 16).
const checksumLimit = 16

// Syncable — TS SyncableStore: wraps store + vectors + embedder. SyncStore
// is the subset of *store.Store (and core.Store) the sync engine touches,
// plus the sync_manifest helpers.
type SyncStore interface {
	GetAll(project string, limit int64) ([]core.Observation, error)
	GetByID(id string) (core.Observation, bool, error)
	Save(obs core.Observation) (core.SaveResult, error)
	Update(id string, patch map[string]any) error
	Delete(id string, hard bool) error
	UpdateDecay(id string, strength float64, accessCount int64, lastAccessed int64) error
	GetRelations(obsID string) ([]core.Relation, error)
	SaveRelation(r core.Relation) error
	Stats(project *string) (core.StoreStats, error)
	GetSyncState(nodeID string) (int64, error)
	SaveSyncState(nodeID string, lastSyncAt, obsCount int64, checksum string) error
	LoadNodeID() (string, error)
	SaveNodeID(id string) error
}

type Syncable struct {
	store    SyncStore
	vectors  core.Vectors
	embedder core.Embedder
	nodeID   string
}

// NewSyncable — recovers this node's persisted identity (first run
// generates one and stores it).
func NewSyncable(st SyncStore, vectors core.Vectors, embedder core.Embedder) (*Syncable, error) {
	nodeID, err := st.LoadNodeID()
	if err != nil {
		return nil, fmt.Errorf("node id: %w", err)
	}
	if nodeID == "" {
		nodeID = GenerateNodeID()
		if err := st.SaveNodeID(nodeID); err != nil {
			return nil, fmt.Errorf("node id persist: %w", err)
		}
	}
	return &Syncable{store: st, vectors: vectors, embedder: embedder, nodeID: nodeID}, nil
}

// Manifest — TS manifest(): stats + checksum + last sync for this node.
func (sy *Syncable) Manifest() (core.SyncManifest, error) {
	stats, err := sy.store.Stats(nil)
	if err != nil {
		return core.SyncManifest{}, err
	}
	sum, err := sy.computeChecksum()
	if err != nil {
		return core.SyncManifest{}, err
	}
	last, err := sy.store.GetSyncState(sy.nodeID)
	if err != nil {
		return core.SyncManifest{}, err
	}
	return core.SyncManifest{
		NodeID:     sy.nodeID,
		LastSyncAt: last,
		ObsCount:   stats.TotalObservations,
		Checksum:   sum,
	}, nil
}

// ExportChunk — TS exportChunk(since, strategy): everything updated after
// `since` (not deleted), with decay state, related relations and
// strategy-dependent vector entries.
func (sy *Syncable) ExportChunk(since int64, strategy core.VectorSyncStrategy) (*core.SyncChunk, error) {
	all, err := sy.store.GetAll("", maxChunkObs)
	if err != nil {
		return nil, fmt.Errorf("exportChunk getAll: %w", err)
	}
	manifest, err := sy.Manifest()
	if err != nil {
		return nil, err
	}

	chunk := &core.SyncChunk{
		Manifest:     manifest,
		Observations: []core.Observation{},
		Relations:    []core.Relation{},
		DecayState:   []core.DecayStateEntry{},
		Vectors:      []core.VectorSyncEntry{},
		Strategy:     strategy,
	}
	for i := range all {
		o := &all[i]
		if o.UpdatedAt <= since || o.DeletedAt != nil {
			continue
		}
		chunk.Observations = append(chunk.Observations, *o)
		chunk.DecayState = append(chunk.DecayState, core.DecayStateEntry{
			ObsID:        o.ID,
			Strength:     o.Strength,
			AccessCount:  o.AccessCount,
			LastAccessed: o.LastAccessed,
		})
		if strategy == core.VectorSyncSharedModel {
			// TS parity: entries are placeholders with empty embeddings
			// (the TS exporter never populated them either); the receiver
			// falls through to re-embed when it sees empties.
			chunk.Vectors = append(chunk.Vectors, core.VectorSyncEntry{
				ObsID:      o.ID,
				Embeddings: core.EmbeddingMap{},
				Embedder:   sy.embedder.ModelID(),
			})
		}
		rels, err := sy.store.GetRelations(o.ID)
		if err != nil {
			return nil, fmt.Errorf("exportChunk relations: %w", err)
		}
		chunk.Relations = append(chunk.Relations, rels...)
	}
	return chunk, nil
}

// ImportChunk — TS importChunk(): per-observation merge with conflict
// resolution, relation upsert (duplicate-key errors ignored), last-sync
// update. Export order matters: ImportChunk writes the marker AFTER
// Manifest() computes the checksum, mirroring the TS sequence.
func (sy *Syncable) ImportChunk(chunk *core.SyncChunk) (core.SyncResult, error) {
	res := core.SyncResult{Conflicts: []core.ConflictEntry{}}
	for i := range chunk.Observations {
		remote := &chunk.Observations[i]
		local, ok, err := sy.store.GetByID(remote.ID)
		if err != nil {
			return res, fmt.Errorf("importChunk getById: %w", err)
		}
		if !ok {
			if _, err := sy.store.Save(*remote); err != nil {
				return res, fmt.Errorf("importChunk save: %w", err)
			}
			if err := sy.syncVectors(remote, chunk); err != nil {
				return res, err
			}
			res.Imported++
			continue
		}
		if local.ContentHash == remote.ContentHash {
			// Identical content — union of decay state (TS: max access/strength).
			for _, d := range chunk.DecayState {
				if d.ObsID == remote.ID {
					acc := local.AccessCount
					if d.AccessCount > acc {
						acc = d.AccessCount
					}
					str := local.Strength
					if d.Strength > str {
						str = d.Strength
					}
					if err := sy.store.UpdateDecay(local.ID, str, acc, time.Now().UnixMilli()); err != nil {
						return res, err
					}
					break
				}
			}
			res.Skipped++
			continue
		}
		// Content differs — resolve (revision_count, then updated_at).
		resolution := sy.ResolveConflict(&local, remote)
		switch resolution.Winner {
		case "remote":
			patch := obsToPatch(remote)
			if err := sy.store.Update(local.ID, patch); err != nil {
				return res, err
			}
			if err := sy.syncVectors(remote, chunk); err != nil {
				return res, err
			}
			res.Imported++
		default: // local wins — no action (TS default resolver has no merge)
			res.Skipped++
		}
		res.Conflicts = append(res.Conflicts, core.ConflictEntry{
			LocalID:  local.ID,
			RemoteID: remote.ID,
			Reason:   resolution.Reason,
		})
	}
	// Relations — duplicate-key errors ignored (TS .catch(() => {})).
	for _, rel := range chunk.Relations {
		_ = sy.store.SaveRelation(rel)
	}
	// Update last sync timestamp.
	manifest, err := sy.Manifest()
	if err != nil {
		return res, err
	}
	if err := sy.store.SaveSyncState(sy.nodeID, time.Now().UnixMilli(), manifest.ObsCount, manifest.Checksum); err != nil {
		return res, err
	}
	return res, nil
}

// ResolveConflict — TS default strategy: higher revision_count wins (more
// evolved); tie → last write wins.
func (sy *Syncable) ResolveConflict(local, remote *core.Observation) core.ConflictResolution {
	if remote.RevisionCnt > local.RevisionCnt {
		return core.ConflictResolution{
			Winner: "remote",
			Reason: fmt.Sprintf("remote has higher revision (%d vs %d)", remote.RevisionCnt, local.RevisionCnt),
		}
	}
	if local.RevisionCnt > remote.RevisionCnt {
		return core.ConflictResolution{
			Winner: "local",
			Reason: fmt.Sprintf("local has higher revision (%d vs %d)", local.RevisionCnt, remote.RevisionCnt),
		}
	}
	if remote.UpdatedAt > local.UpdatedAt {
		return core.ConflictResolution{
			Winner: "remote",
			Reason: fmt.Sprintf("remote is newer (%s)", iso(remote.UpdatedAt)),
		}
	}
	return core.ConflictResolution{
		Winner: "local",
		Reason: fmt.Sprintf("local is newer or equal (%s)", iso(local.UpdatedAt)),
	}
}

// syncVectors — TS _syncVectors: shared-model consumes portable entries;
// anything else re-embeds from text (always safe).
func (sy *Syncable) syncVectors(obs *core.Observation, chunk *core.SyncChunk) error {
	if chunk.Strategy == core.VectorSyncSkip {
		return nil
	}
	if chunk.Strategy == core.VectorSyncSharedModel {
		for _, v := range chunk.Vectors {
			if v.ObsID == obs.ID && v.Embedder == sy.embedder.ModelID() {
				if len(v.Embeddings.Root) > 0 {
					return sy.vectors.Insert(obs.ID, v.Embeddings)
				}
				break // TS falls through to re-embed on the empty placeholder
			}
		}
	}
	emb, err := sy.embedder.Embed(obs)
	if err != nil {
		return fmt.Errorf("sync re-embed %s: %w", obs.ID, err)
	}
	return sy.vectors.Insert(obs.ID, emb)
}

// computeChecksum — TS _computeChecksum: SHA-256 over the sorted-joined
// ids of up to 10000 observations, hex, first 16 chars.
func (sy *Syncable) computeChecksum() (string, error) {
	all, err := sy.store.GetAll("", 10000)
	if err != nil {
		return "", err
	}
	ids := make([]string, len(all))
	for i, o := range all {
		ids[i] = o.ID
	}
	sort.Strings(ids)
	h := sha256.Sum256([]byte(strings.Join(ids, ",")))
	return hex.EncodeToString(h[:])[:checksumLimit], nil
}

// obsToPatch — store.Update patch from a remote observation. The caller
// sets updated_at to now, matching TS `{...remote, updated_at: Date.now()}`.
func obsToPatch(o *core.Observation) map[string]any {
	return map[string]any{
		"title": o.Title, "type": o.Type, "content": o.Content,
		"verbatim": o.Verbatim, "topic_key": o.TopicKey, "scope": o.Scope,
		"project": o.Project, "room": o.Room, "session_id": o.SessionID,
		"agent": o.Agent, "prompt_context": o.PromptContext, "privacy": o.Privacy,
		"content_hash": o.ContentHash, "strength": o.Strength,
		"access_count": o.AccessCount, "last_accessed": o.LastAccessed,
		"archived_at": o.ArchivedAt, "superseded_by": o.SupersededBy,
		"duplicate_count": o.DuplicateCnt, "revision_count": o.RevisionCnt,
		"last_seen_at": o.LastSeenAt, "deleted_at": o.DeletedAt,
		"created_at": o.CreatedAt, "updated_at": time.Now().UnixMilli(),
	}
}

func iso(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339) }

// GenerateNodeID — TS generateNodeId(): node_ + 8 hex chars (TS uses 6
// base36 chars; same spirit, stronger entropy).
func GenerateNodeID() string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("node_%x", time.Now().UnixNano()%0xffffffffff)
	}
	return "node_" + hex.EncodeToString(buf)
}
