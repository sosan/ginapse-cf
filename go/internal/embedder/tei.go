// Package embedder — TEI (Text Embeddings Inference) HTTP embedder.
//
// Go counterpart of src/adapters/self-hosted/TEIEmbedder.ts. TEI serves one
// model per instance and batches internally, so the four palace-level texts go
// in a single request.
//
//	TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768
//
// Unlike the Ollama adapter there is no offline fallback: TEI is an explicit
// backend choice, and silently degrading would hide a misconfiguration.
package embedder

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"ginapse-go/internal/core"
)

const (
	teiDefaultURL   = "http://localhost:8091"
	teiDefaultModel = "BAAI/bge-base-en-v1.5"
	teiDefaultDims  = 768
)

type TEI struct {
	URL   string
	Model string
	dims  int
	// rerankURL — instancia TEI con modelo reranker (p. ej. bge-reranker-base).
	// Vacío → mismo URL (solo si el modelo servido soporta /rerank).
	rerankURL string
	client    http.Client
}

// NewTEI reads TEI_URL / TEI_MODEL / TEI_DIMS (with GINAPSE_ prefixed
// aliases). Dims must match the ClickHouse usearch index (768 by default).
func NewTEI() *TEI {
	url := envFirst("TEI_URL", "GINAPSE_TEI_URL")
	if url == "" {
		url = teiDefaultURL
	}
	model := envFirst("TEI_MODEL", "GINAPSE_TEI_MODEL")
	if model == "" {
		model = teiDefaultModel
	}
	dims := teiDefaultDims
	if raw := envFirst("TEI_DIMS", "GINAPSE_TEI_DIMS"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			dims = parsed
		}
	}
	rerankURL := envFirst("TEI_RERANK_URL", "GINAPSE_TEI_RERANK_URL")
	if rerankURL == "" {
		rerankURL = url
	}
	return &TEI{
		URL:       strings.TrimRight(url, "/"),
		Model:     model,
		dims:      dims,
		rerankURL: strings.TrimRight(rerankURL, "/"),
		client:    http.Client{Timeout: 300 * time.Second}, // cola TEI en CPU puede tardar minutos bajo carga
	}
}

func envFirst(keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

func (t *TEI) ModelID() string { return "tei/" + t.Model }
func (t *TEI) Dims() int64     { return int64(t.dims) }

// Embed — the four palace levels in one batched TEI call.
func (t *TEI) Embed(obs *core.Observation) (core.EmbeddingMap, error) {
	texts := []string{
		teiRootText(obs),
		teiWingText(obs),
		teiRoomText(obs),
		teiDrawerText(obs),
	}
	vectors, err := t.batchEmbed(texts)
	if err != nil {
		return core.EmbeddingMap{}, err
	}
	if len(vectors) != 4 {
		return core.EmbeddingMap{}, fmt.Errorf("tei: expected 4 vectors, got %d", len(vectors))
	}
	return core.EmbeddingMap{
		Root: vectors[0], Wing: vectors[1], Room: vectors[2], Drawer: vectors[3],
	}, nil
}

func (t *TEI) EmbedQuery(text string, _ map[string]any) ([]float64, error) {
	vectors, err := t.batchEmbed([]string{text})
	if err != nil {
		return nil, err
	}
	if len(vectors) == 0 {
		return nil, fmt.Errorf("tei: empty response")
	}
	return vectors[0], nil
}

// Rerank — POST /rerank (cross-encoder bge-reranker). Devuelve un score por
// documento, en el mismo orden que docs.
func (t *TEI) Rerank(query string, docs []core.RerankDoc) ([]float64, error) {
	documents := make([]string, len(docs))
	for i, d := range docs {
		documents[i] = d.Text
	}
	payload, err := json.Marshal(map[string]any{"query": query, "documents": documents})
	if err != nil {
		return nil, err
	}
	resp, err := t.client.Post(t.rerankURL+"/rerank", "application/json", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("tei rerank: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("tei rerank: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	// TEI devuelve [{index, score}, ...]; se ordena por index.
	var raw []struct {
		Index int     `json:"index"`
		Score float64 `json:"score"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("tei rerank: decode: %w", err)
	}
	scores := make([]float64, len(docs))
	for _, r := range raw {
		if r.Index >= 0 && r.Index < len(scores) {
			scores[r.Index] = r.Score
		}
	}
	return scores, nil
}

// HealthCheck — GET /info; returns the served model and server version.
func (t *TEI) HealthCheck() (model, version string, err error) {
	resp, err := t.client.Get(t.URL + "/info")
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", "", fmt.Errorf("tei /info: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var info struct {
		ModelID string `json:"model_id"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", "", err
	}
	return info.ModelID, info.Version, nil
}

func (t *TEI) batchEmbed(texts []string) ([][]float64, error) {
	payload, err := json.Marshal(map[string]any{"inputs": texts, "normalize": true})
	if err != nil {
		return nil, err
	}
	resp, err := t.client.Post(t.URL+"/embed", "application/json", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("tei embed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("tei embed: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var vectors [][]float64
	if err := json.NewDecoder(resp.Body).Decode(&vectors); err != nil {
		return nil, fmt.Errorf("tei embed: decode: %w", err)
	}
	for i, vector := range vectors {
		if len(vector) != t.dims {
			return nil, fmt.Errorf("tei: vector %d has %d dims, expected %d (check TEI_DIMS and TEI_MODEL)", i, len(vector), t.dims)
		}
	}
	return vectors, nil
}

// ── Palace-level text builders (mirror TEIEmbedder.ts) ───────────

func teiRootText(obs *core.Observation) string {
	parts := []string{
		obs.Title, obs.Type, obs.Project, deref(obs.TopicKey), obs.Content, deref(obs.Verbatim),
	}
	return joinNonEmpty(parts, " | ")
}

func teiWingText(obs *core.Observation) string {
	return joinNonEmpty([]string{
		"project:" + obs.Project, "type:" + obs.Type, "scope:" + obs.Scope,
	}, " ")
}

func teiRoomText(obs *core.Observation) string {
	parts := []string{}
	if obs.Room != nil && *obs.Room != "" {
		parts = append(parts, "room:"+*obs.Room)
	}
	parts = append(parts, deref(obs.TopicKey), obs.Type, obs.Title)
	return joinNonEmpty(parts, " ")
}

func teiDrawerText(obs *core.Observation) string {
	return joinNonEmpty([]string{obs.Content, deref(obs.Verbatim)}, "\n\n")
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func joinNonEmpty(parts []string, sep string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, sep)
}
