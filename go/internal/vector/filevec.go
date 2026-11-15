// Package vector — Fase-1 production vector store: JSON-file-backed,
// brute-force cosine (HNSW lands in Fase 2). Implements core.Vectors.
package vector

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"ginapse-go/internal/core"
)

type entry struct {
	ID    string            `json:"id"`
	Embed core.EmbeddingMap `json:"embed"`
}

type FileStore struct {
	mu      sync.Mutex
	path    string
	entries []entry
	index   map[string]int
}

func OpenFile(path string) (*FileStore, error) {
	fs := &FileStore{path: path, index: map[string]int{}}
	if path == "" {
		return fs, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fs, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(b, &fs.entries); err != nil {
		return nil, err
	}
	for i, e := range fs.entries {
		fs.index[e.ID] = i
	}
	return fs, nil
}

// Entries — all stored entries (used by the one-time legacy import).
func (fs *FileStore) Entries() []entry { return fs.entries }

func (fs *FileStore) flushLocked() error {
	if fs.path == "" {
		return nil
	}
	if dir := filepath.Dir(fs.path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	b, err := json.Marshal(fs.entries)
	if err != nil {
		return err
	}
	tmp := fs.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, fs.path)
}

func (fs *FileStore) Insert(id string, e core.EmbeddingMap) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if i, ok := fs.index[id]; ok {
		fs.entries[i].Embed = e
		return fs.flushLocked()
	}
	fs.index[id] = len(fs.entries)
	fs.entries = append(fs.entries, entry{ID: id, Embed: e})
	return fs.flushLocked()
}

func (fs *FileStore) Delete(ids []string) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	changed := false
	for _, id := range ids {
		i, ok := fs.index[id]
		if !ok {
			continue
		}
		fs.entries = append(fs.entries[:i], fs.entries[i+1:]...)
		delete(fs.index, id)
		// rebuild index
		for j := i; j < len(fs.entries); j++ {
			fs.index[fs.entries[j].ID] = j
		}
		changed = true
	}
	if changed {
		return fs.flushLocked()
	}
	return nil
}

func (fs *FileStore) Query(embedding []float64, level string, topK int, threshold float64, hasThreshold bool) ([]core.VectorMatch, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	matches := []core.VectorMatch{}
	for _, e := range fs.entries {
		var v []float64
		switch level {
		case "root":
			v = e.Embed.Root
		case "wing":
			v = e.Embed.Wing
		case "room":
			v = e.Embed.Room
		default:
			v = e.Embed.Drawer
		}
		score := core.CosineSim(embedding, v)
		if hasThreshold && score < threshold {
			continue
		}
		matches = append(matches, core.VectorMatch{ID: e.ID, Score: score})
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].Score > matches[j].Score })
	if len(matches) > topK {
		matches = matches[:topK]
	}
	return matches, nil
}
