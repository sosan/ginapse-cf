package vector

// SQLiteVec — Fase-2 durable vector store: float32 blobs in the same SQLite
// DB as the observations, in-memory pure-Go HNSW per (level, dims), rebuilt
// from the table on Open. Replaces the legacy JSON-file store by default;
// GINAPSE_VECTORS keeps selecting the FileStore for backward compatibility.
// Managed Postgres (e.g. TigerData / pgvector) remains a TS self-hosted-mode
// option — not needed by the single-binary Go port.

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"

	core "ginapse-go/internal/core"
	_ "modernc.org/sqlite" // pure-Go driver, same as store
)

const sqliteVecSchema = `
CREATE TABLE IF NOT EXISTS vectors (
  id    TEXT NOT NULL,
  level TEXT NOT NULL,
  dims  INTEGER NOT NULL,
  vec   BLOB NOT NULL,
  PRIMARY KEY (id, level)
)`

var vecLevels = []string{"root", "wing", "room", "drawer"}

type levelKey struct {
	level string
	dims  int
}

type SQLiteVec struct {
	mu  sync.Mutex
	db  *sql.DB
	idx map[levelKey]*HNSW
}

// OpenSQLite opens (creating if needed) the vectors table inside dbPath and
// builds the HNSW indexes from its contents.
func OpenSQLite(dbPath string) (*SQLiteVec, error) {
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec("PRAGMA journal_mode = WAL"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(sqliteVecSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("vectors schema: %w", err)
	}
	sv := &SQLiteVec{db: db, idx: map[levelKey]*HNSW{}}
	if err := sv.load(); err != nil {
		db.Close()
		return nil, err
	}
	return sv, nil
}

func (sv *SQLiteVec) load() error {
	rows, err := sv.db.Query(`SELECT id, level, dims, vec FROM vectors`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, level string
		var dims int
		var blob []byte
		if err := rows.Scan(&id, &level, &dims, &blob); err != nil {
			return err
		}
		key := levelKey{level, dims}
		h := sv.idx[key]
		if h == nil {
			h = NewHNSW(dims)
			sv.idx[key] = h
		}
		h.Insert(id, decodeVec(blob))
	}
	return rows.Err()
}

func (sv *SQLiteVec) Close() error { return sv.db.Close() }

// vectorMetaSchema — embedder version stamping for drift detection
// (TS: LanceDBStore.embedderVersion).
const vectorMetaSchema = `
CREATE TABLE IF NOT EXISTS vector_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
)`

// ensureMeta — create the meta table lazily (SQLiteVec may be opened on a
// DB that predates it).
func (sv *SQLiteVec) ensureMeta() error {
	_, err := sv.db.Exec(vectorMetaSchema)
	return err
}

// EmbedderVersion — the model id that produced the stored vectors
// ("" if never stamped).
func (sv *SQLiteVec) EmbedderVersion() (string, error) {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	if err := sv.ensureMeta(); err != nil {
		return "", err
	}
	var v string
	err := sv.db.QueryRow(`SELECT value FROM vector_meta WHERE key = 'embedder'`).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

// SetEmbedderVersion — stamp the current embedder after a (re)build.
func (sv *SQLiteVec) SetEmbedderVersion(version string) error {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	if err := sv.ensureMeta(); err != nil {
		return err
	}
	_, err := sv.db.Exec(`
		INSERT INTO vector_meta (key, value) VALUES ('embedder', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, version)
	return err
}

// StaleDimsIDs — ids whose stored vectors use dims ≠ currentDims (legacy
// 256d hash vectors under a 384d FastEmbed, e.g.). Implements the core
// StaleDimsProbe optional interface; doctor uses it to offer re-embedding.
func (sv *SQLiteVec) StaleDimsIDs(currentDims int64) ([]string, error) {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	rows, err := sv.db.Query(`SELECT DISTINCT id FROM vectors WHERE dims != ?`, currentDims)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Len — total live vectors across all indexes.
func (sv *SQLiteVec) Len() int {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	n := 0
	for _, h := range sv.idx {
		n += h.Len()
	}
	return n
}

// ImportFromFile — one-time migration from the legacy JSON-file store when
// the SQLite table is empty. No-op if the file doesn't exist.
func (sv *SQLiteVec) ImportFromFile(path string) (int, error) {
	if path == "" {
		return 0, nil
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	legacy, err := OpenFile(path)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range legacy.Entries() {
		if err := sv.Insert(e.ID, e.Embed); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Insert — upserts one EmbeddingMap: each level's vector goes to the table
// and to the matching HNSW. If an id's dims change for a level (e.g. re-embed
// after switching embedders), the old-dims row is removed first.
func (sv *SQLiteVec) Insert(id string, e core.EmbeddingMap) error {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	ctx := context.Background()
	vecs := map[string][]float64{"root": e.Root, "wing": e.Wing, "room": e.Room, "drawer": e.Drawer}

	// Drop rows of levels that no longer exist or changed dims.
	oldRows, err := sv.db.Query(`SELECT level, dims FROM vectors WHERE id = ?`, id)
	if err != nil {
		return err
	}
	type oldRow struct {
		level string
		dims  int
	}
	var olds []oldRow
	for oldRows.Next() {
		var r oldRow
		if err := oldRows.Scan(&r.level, &r.dims); err != nil {
			oldRows.Close()
			return err
		}
		olds = append(olds, r)
	}
	oldRows.Close()
	for _, o := range olds {
		v, ok := vecs[o.level]
		if !ok || len(v) != o.dims {
			if _, err := sv.db.Exec(`DELETE FROM vectors WHERE id = ? AND level = ?`, id, o.level); err != nil {
				return err
			}
			if h := sv.idx[levelKey(o)]; h != nil {
				h.Delete(id)
			}
		}
	}

	for _, level := range vecLevels {
		v := vecs[level]
		if len(v) == 0 {
			continue
		}
		blob := encodeVec(v)
		if _, err := sv.db.ExecContext(ctx, `INSERT INTO vectors (id, level, dims, vec) VALUES (?, ?, ?, ?)
			ON CONFLICT (id, level) DO UPDATE SET dims = excluded.dims, vec = excluded.vec`,
			id, level, len(v), blob); err != nil {
			return err
		}
		key := levelKey{level, len(v)}
		h := sv.idx[key]
		if h == nil {
			h = NewHNSW(len(v))
			sv.idx[key] = h
		}
		h.Insert(id, decodeVec(blob))
	}
	return nil
}

// Query — HNSW over the (level, dims) index. Returns cosine similarity scores
// (higher = better), as core.Vectors expects.
func (sv *SQLiteVec) Query(embedding []float64, level string, topK int, threshold float64, hasThreshold bool) ([]core.VectorMatch, error) {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	h := sv.idx[levelKey{level, len(embedding)}]
	if h == nil || topK <= 0 {
		return []core.VectorMatch{}, nil
	}
	cands := h.Search(f64ToF32(embedding), topK, efFor(len(embedding), topK))
	out := make([]core.VectorMatch, 0, len(cands))
	for _, c := range cands {
		score := 1 - c.dist
		if hasThreshold && score < threshold {
			continue
		}
		out = append(out, core.VectorMatch{ID: c.id, Score: score})
	}
	return out, nil
}

// Delete — removes rows and tombstones the in-memory nodes.
func (sv *SQLiteVec) Delete(ids []string) error {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	for _, id := range ids {
		rows, err := sv.db.Query(`SELECT level, dims FROM vectors WHERE id = ?`, id)
		if err != nil {
			return err
		}
		type loc struct {
			level string
			dims  int
		}
		var locs []loc
		for rows.Next() {
			var l loc
			if err := rows.Scan(&l.level, &l.dims); err != nil {
				rows.Close()
				return err
			}
			locs = append(locs, l)
		}
		rows.Close()
		for _, l := range locs {
			if _, err := sv.db.Exec(`DELETE FROM vectors WHERE id = ? AND level = ?`, id, l.level); err != nil {
				return err
			}
			if h := sv.idx[levelKey(l)]; h != nil {
				h.Delete(id)
			}
		}
	}
	return nil
}

// ── serialization ────────────────────────────

func encodeVec(v []float64) []byte {
	blob := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(blob[i*4:], math.Float32bits(float32(x)))
	}
	return blob
}

func decodeVec(blob []byte) []float32 {
	v := make([]float32, len(blob)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[i*4:]))
	}
	return v
}

func f64ToF32(v []float64) []float32 {
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(x)
	}
	return out
}
