//go:build !cgo

// fastembed_nocgo.go — static-binary stub. The ONNX runtime binding
// (onnxruntime_go) requires CGO, so CGO_ENABLED=0 builds get this stub:
// NewFastEmbed always errors and the CLI degrades to the offline hash
// embedder (or GINAPSE_EMBEDDER=ollama) with a stderr warning.
package embedder

import (
	"errors"

	core "ginapse-go/internal/core"
)

// FastEmbed — placeholder type so callers compile; never instantiated.
type FastEmbed struct{}

// NewFastEmbed — always fails without CGO.
func NewFastEmbed() (*FastEmbed, error) {
	return nil, errors.New("fastembed needs CGO (onnxruntime); rebuild with CGO_ENABLED=1 or set GINAPSE_EMBEDDER=hash|ollama")
}

func (f *FastEmbed) ModelID() string { return "fastembed/bge-small-en-v1.5" }
func (f *FastEmbed) Dims() int64     { return 384 }

func (f *FastEmbed) Embed(obs *core.Observation) (core.EmbeddingMap, error) {
	return core.EmbeddingMap{}, errors.New("fastembed unavailable in CGO_ENABLED=0 build")
}

func (f *FastEmbed) EmbedQuery(text string, _ map[string]any) ([]float64, error) {
	return nil, errors.New("fastembed unavailable in CGO_ENABLED=0 build")
}
