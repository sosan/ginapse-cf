// Package vector — Qdrant REST adapter, compatible with the TS QdrantStore.
package vector

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"ginapse-go/internal/core"
)

var qdrantLevels = []string{"root", "wing", "room", "drawer"}

type QdrantConfig struct {
	URL     string
	APIKey  string
	Dims    int
	Timeout time.Duration
}

type QdrantVec struct {
	baseURL string
	apiKey  string
	dims    int
	client  *http.Client

	initMu      sync.Mutex
	initialized bool
}

// OpenQdrant verifies the server is reachable; collections are created lazily
// when the first insert or query runs. Dims must match the active embedder.
func OpenQdrant(cfg QdrantConfig) (*QdrantVec, error) {
	baseURL := strings.TrimRight(cfg.URL, "/")
	if baseURL == "" {
		baseURL = "http://localhost:6333"
	}
	baseURL, err := normalizeQdrantURL(baseURL)
	if err != nil {
		return nil, err
	}
	if cfg.Dims <= 0 {
		return nil, fmt.Errorf("qdrant dimensions must be positive, got %d", cfg.Dims)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	q := &QdrantVec{
		baseURL: baseURL,
		apiKey:  cfg.APIKey,
		dims:    cfg.Dims,
		client:  &http.Client{Timeout: cfg.Timeout},
	}
	resp, err := q.request(http.MethodGet, "collections", nil)
	if err != nil {
		return nil, fmt.Errorf("connect to qdrant: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := q.responseError(resp, http.MethodGet, "collections")
		resp.Body.Close()
		return nil, err
	}
	resp.Body.Close()
	return q, nil
}

func (q *QdrantVec) Close() error {
	q.client.CloseIdleConnections()
	return nil
}

func (q *QdrantVec) ensureCollections() error {
	q.initMu.Lock()
	defer q.initMu.Unlock()
	if q.initialized {
		return nil
	}
	for _, level := range qdrantLevels {
		name := "ginapse_" + level
		resp, err := q.request(http.MethodGet, "collections/"+name, nil)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			body := map[string]any{"vectors": map[string]any{"size": q.dims, "distance": "Cosine"}}
			created, err := q.request(http.MethodPut, "collections/"+name, body)
			if err != nil {
				return err
			}
			if created.StatusCode < 200 || created.StatusCode >= 300 {
				err := q.responseError(created, http.MethodPut, "collections/"+name)
				created.Body.Close()
				return err
			}
			created.Body.Close()
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := q.responseError(resp, http.MethodGet, "collections/"+name)
			resp.Body.Close()
			return err
		}
		resp.Body.Close()
	}
	q.initialized = true
	return nil
}

func (q *QdrantVec) Insert(id string, embeddings core.EmbeddingMap) error {
	if err := q.ensureCollections(); err != nil {
		return err
	}
	vectors := map[string][]float64{
		"root": embeddings.Root, "wing": embeddings.Wing,
		"room": embeddings.Room, "drawer": embeddings.Drawer,
	}
	for _, level := range qdrantLevels {
		vector := vectors[level]
		if len(vector) == 0 {
			continue
		}
		if len(vector) != q.dims {
			return fmt.Errorf("qdrant %s vector has %d dimensions; collection is configured for %d (set GINAPSE_QDRANT_DIMS to match the embedder)", level, len(vector), q.dims)
		}
		for i, value := range vector {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return fmt.Errorf("qdrant %s vector contains non-finite value at index %d", level, i)
			}
		}
		point := map[string]any{
			"id":     qdrantPointID(id),
			"vector": vector,
			"payload": map[string]any{
				"obs_id": id,
				"level":  level,
			},
		}
		body := map[string]any{"points": []any{point}}
		resp, err := q.request(http.MethodPut, "collections/ginapse_"+level+"/points?wait=true", body)
		if err != nil {
			return err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := q.responseError(resp, http.MethodPut, "collections/ginapse_"+level+"/points")
			resp.Body.Close()
			return err
		}
		resp.Body.Close()
	}
	return nil
}

func (q *QdrantVec) Query(embedding []float64, level string, topK int, threshold float64, hasThreshold bool) ([]core.VectorMatch, error) {
	if !validQdrantLevel(level) || topK <= 0 || len(embedding) != q.dims {
		return []core.VectorMatch{}, nil
	}
	if err := q.ensureCollections(); err != nil {
		return nil, err
	}
	body := map[string]any{
		"vector":       embedding,
		"limit":        topK,
		"with_payload": true,
		"with_vector":  false,
	}
	if hasThreshold {
		body["score_threshold"] = threshold
	}
	resp, err := q.request(http.MethodPost, "collections/ginapse_"+level+"/points/search", body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, q.responseError(resp, http.MethodPost, "collections/ginapse_"+level+"/points/search")
	}
	var response struct {
		Result []struct {
			Score   float64        `json:"score"`
			Payload map[string]any `json:"payload"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fmt.Errorf("decode qdrant search response: %w", err)
	}
	matches := make([]core.VectorMatch, 0, len(response.Result))
	for _, result := range response.Result {
		id, ok := result.Payload["obs_id"].(string)
		if !ok || id == "" {
			continue
		}
		matches = append(matches, core.VectorMatch{ID: id, Score: result.Score})
	}
	return matches, nil
}

func (q *QdrantVec) Delete(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := q.ensureCollections(); err != nil {
		return err
	}
	pointIDs := make([]uint64, len(ids))
	for i, id := range ids {
		pointIDs[i] = qdrantPointID(id)
	}
	for _, level := range qdrantLevels {
		resp, err := q.request(http.MethodPost, "collections/ginapse_"+level+"/points/delete?wait=true", map[string]any{"points": pointIDs})
		if err != nil {
			return err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := q.responseError(resp, http.MethodPost, "collections/ginapse_"+level+"/points/delete")
			resp.Body.Close()
			return err
		}
		resp.Body.Close()
	}
	return nil
}

func (q *QdrantVec) request(method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode qdrant request: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	endpoint := q.baseURL + "/" + strings.TrimLeft(path, "/")
	req, err := http.NewRequest(method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if q.apiKey != "" {
		req.Header.Set("api-key", q.apiKey)
	}
	resp, err := q.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("qdrant %s %s: %w", method, path, err)
	}
	return resp, nil
}

func (q *QdrantVec) responseError(resp *http.Response, method, path string) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("qdrant %s %s failed: %s: %s", method, path, resp.Status, strings.TrimSpace(string(body)))
}

func validQdrantLevel(level string) bool {
	for _, allowed := range qdrantLevels {
		if level == allowed {
			return true
		}
	}
	return false
}

// qdrantPointID mirrors src/adapters/self-hosted/QdrantStore.ts hashId exactly.
// Its 32-bit hash is retained for cross-runtime interoperability.
func qdrantPointID(id string) uint64 {
	hash := int32(0)
	for _, unit := range utf16.Encode([]rune(id)) {
		hash = int32(uint32(hash)*31) + int32(unit)
	}
	if hash < 0 {
		return uint64(-int64(hash))
	}
	return uint64(hash)
}

// Keep URL parsing available to callers configuring authenticated remote hosts.
func normalizeQdrantURL(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("qdrant URL must use http or https")
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("qdrant URL must include a host")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}
