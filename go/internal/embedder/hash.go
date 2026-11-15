package embedder

import (
	core "ginapse-go/internal/core"
)

// Hash — the degraded offline embedder (deterministic token-hash projection,
// 256d). Same output as the Ollama embedder's unreachable fallback. Selected
// with GINAPSE_EMBEDDER=hash, or automatically when the fastembed model /
// ONNX runtime can't be prepared.
type Hash struct {
	dimCount int
}

func NewHash() *Hash { return &Hash{dimCount: DefaultDims} }

func (h *Hash) ModelID() string { return "hash/offline" }
func (h *Hash) Dims() int64     { return int64(h.dimCount) }

func (h *Hash) Embed(obs *core.Observation) (core.EmbeddingMap, error) {
	text := obs.Title + "\n" + obs.Content
	return core.EmbeddingMap{
		Root:   hashProjection(text, h.dimCount),
		Wing:   hashProjection(obs.Title, h.dimCount),
		Room:   hashProjection(core.BuildRoom(core.ObsType(obs.Type)), h.dimCount),
		Drawer: hashProjection(text, h.dimCount),
	}, nil
}

func (h *Hash) EmbedQuery(text string, _ map[string]any) ([]float64, error) {
	return hashProjection(text, h.dimCount), nil
}
