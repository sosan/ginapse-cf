// Package embedder — Fase-1 production embedder (degraded mode).
//
// The TS OllamaEmbedder posts to a local Ollama instance. In this port a
// successful HTTP round-trip uses the real model; when Ollama is unreachable
// (local-first default: no network at all) it falls back to a deterministic
// token-hash projection so the binary stays fully functional offline.
// Model routing (json2vec guard) and HNSW land in later fases.
package embedder

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"ginapse-go/internal/core"
)

const DefaultDims = 256

type Ollama struct {
	URL      string // e.g. http://127.0.0.1:11434
	Model    string // e.g. nomic-embed-text
	dimCount int
	client   http.Client
}

func NewOllama() *Ollama {
	url := os.Getenv("GINAPSE_OLLAMA_URL")
	if url == "" {
		url = "http://127.0.0.1:11434"
	}
	model := os.Getenv("GINAPSE_OLLAMA_MODEL")
	if model == "" {
		model = "nomic-embed-text"
	}
	return &Ollama{URL: url, Model: model, dimCount: DefaultDims, client: http.Client{Timeout: 10 * time.Second}}
}

func (o *Ollama) ModelID() string { return "ollama/" + o.Model }
func (o *Ollama) Dims() int64     { return int64(o.dimCount) }

func (o *Ollama) Embed(obs *core.Observation) (core.EmbeddingMap, error) {
	text := obs.Title + "\n" + obs.Content
	return core.EmbeddingMap{
		Root:   o.embedOne(text),
		Wing:   o.embedOne(obs.Title),
		Room:   o.embedOne(core.BuildRoom(core.ObsType(obs.Type))),
		Drawer: o.embedOne(text),
	}, nil
}

func (o *Ollama) EmbedQuery(text string, _ map[string]any) ([]float64, error) {
	return o.embedOne(text), nil
}

func (o *Ollama) embedOne(text string) []float64 {
	if v, err := o.remote(text); err == nil {
		return v
	}
	return hashProjection(text, o.dimCount)
}

func (o *Ollama) remote(text string) ([]float64, error) {
	body, err := json.Marshal(map[string]any{"model": o.Model, "prompt": text})
	if err != nil {
		return nil, err
	}
	resp, err := o.client.Post(o.URL+"/api/embeddings", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama status %d", resp.StatusCode)
	}
	var out struct {
		Embedding []float64 `json:"embedding"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if len(out.Embedding) == 0 {
		return nil, fmt.Errorf("ollama empty embedding")
	}
	return out.Embedding, nil
}

// hashProjection — deterministic bag-of-token projection (degraded fallback).
func hashProjection(text string, dims int) []float64 {
	vec := make([]float64, dims)
	for _, tok := range strings.Fields(strings.ToLower(text)) {
		h := fnv32(tok)
		i := int(h % uint32(dims))
		sign := 1.0
		if h&(1<<31) != 0 {
			sign = -1.0
		}
		vec[i] += sign * 1.0
	}
	norm := 0.0
	for _, v := range vec {
		norm += v * v
	}
	norm = math.Sqrt(norm)
	if norm == 0 {
		return vec
	}
	for i := range vec {
		vec[i] /= norm
	}
	return vec
}

func fnv32(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}
