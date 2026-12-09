//go:build cgo

// Package embedder — FastEmbed: in-process ONNX embeddings, no external
// server. Replaces the Ollama HTTP embedder (GINAPSE_EMBEDDER=fastembed,
// the default) so the binary never needs a separate daemon.
//
// Model: BAAI/bge-small-en-v1.5 (384d, CLS pooling + L2 norm, done by
// fastembed-go). Bootstrap:
//
//  1. ONNX runtime shared lib — ONNX_PATH / GINAPSE_ONNX_PATH, else a search
//     over common system locations (the system package ships versioned
//     sonames like libonnxruntime.so.1.23, which the Go binding can't find).
//  2. Model files — cache dir (GINAPSE_MODELS_DIR, default
//     <dir-of-binary>/data/models/fast-bge-small-en-v1.5). fastembed-go's own download
//     URL (storage.googleapis.com/qdrant-fastembed) is dead (403), so we
//     fetch the files from HuggingFace on first run.
package embedder

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	fe "github.com/anush008/fastembed-go"
	tk "github.com/sugarme/tokenizer"

	core "ginapse-go/internal/core"
)

const (
	feModel        = fe.BGESmallENV15
	feModelName    = "fast-bge-small-en-v1.5"
	feDims         = 384
	feModelID      = "fastembed/bge-small-en-v1.5"
	feHFBase       = "https://huggingface.co/BAAI/bge-small-en-v1.5/resolve/main/"
	feMaxBatchSize = 8
)

// feModelFiles — everything the fastembed-go runtime needs in the model dir.
// model_optimized.onnx is the name fastembed-go loads (it's the plain HF
// onnx/model.onnx renamed).
var feModelFiles = map[string]string{
	"tokenizer.json":          "tokenizer.json",
	"config.json":             "config.json",
	"tokenizer_config.json":   "tokenizer_config.json",
	"special_tokens_map.json": "special_tokens_map.json",
	"vocab.txt":               "vocab.txt",
	"model_optimized.onnx":    "onnx/model.onnx",
}

type FastEmbed struct {
	emb *fe.FlagEmbedding
	// mu — serializes ONNX calls. The AsyncScheduler runs Embed/EmbedQuery
	// from concurrent goroutines (multiple mem_save in flight), and the
	// fastembed-go session must not be hit concurrently. ~50ms per embed
	// warm, so the serialization cost is negligible next to correctness.
	mu sync.Mutex
}

// NewFastEmbed prepares the ONNX runtime lib and model files, then loads the
// model. Any failure is returned so the caller can degrade to the hash
// embedder (local-first: the binary must stay functional offline).
func NewFastEmbed() (*FastEmbed, error) {
	if err := ensureOnnxLib(); err != nil {
		return nil, err
	}
	// sugarme/tokenizer caches under $HOME/.cache/tokenizer via a package init
	// (env GO_TOKENIZER is read too late); reassign the exported var so the
	// tokenizer cache also lives next to the binary.
	if os.Getenv("GO_TOKENIZER") == "" {
		tk.CachedDir = filepath.Join(exeDataDir(), "data", "cache", "tokenizer")
	}
	cacheDir, err := ensureModelFiles()
	if err != nil {
		return nil, err
	}
	emb, err := fe.NewFlagEmbedding(&fe.InitOptions{
		Model:                feModel,
		CacheDir:             cacheDir,
		ShowDownloadProgress: boolPtr(false),
	})
	if err != nil {
		return nil, err
	}
	return &FastEmbed{emb: emb}, nil
}

// exeDataDir — directory of the running binary (symlinks resolved).
func exeDataDir() string {
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		return filepath.Dir(exe)
	}
	return "."
}

func boolPtr(b bool) *bool { return &b }

func (f *FastEmbed) ModelID() string { return feModelID }
func (f *FastEmbed) Dims() int64     { return feDims }

// Embed — one batched ONNX call for all four palace levels (serialized; see mu).
func (f *FastEmbed) Embed(obs *core.Observation) (core.EmbeddingMap, error) {
	text := obs.Title + "\n" + obs.Content
	room := core.BuildRoom(core.ObsType(obs.Type))
	f.mu.Lock()
	defer f.mu.Unlock()
	vecs, err := f.emb.Embed([]string{text, obs.Title, room, text}, feMaxBatchSize)
	if err != nil {
		return core.EmbeddingMap{}, err
	}
	return core.EmbeddingMap{
		Root:   f32ToF64(vecs[0]),
		Wing:   f32ToF64(vecs[1]),
		Room:   f32ToF64(vecs[2]),
		Drawer: f32ToF64(vecs[3]),
	}, nil
}

// EmbedQuery — BGE retrieval convention: queries get the "query: " prefix
// (serialized; see mu).
func (f *FastEmbed) EmbedQuery(text string, _ map[string]any) ([]float64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, err := f.emb.QueryEmbed(text)
	if err != nil {
		return nil, err
	}
	return f32ToF64(v), nil
}

func f32ToF64(v []float32) []float64 {
	out := make([]float64, len(v))
	for i, x := range v {
		out[i] = float64(x)
	}
	return out
}

// ensureOnnxLib — locate the shared library and export ONNX_PATH for
// fastembed-go (it reads the env inside NewFlagEmbedding).
func ensureOnnxLib() error {
	if p := os.Getenv("ONNX_PATH"); p != "" {
		return nil
	}
	if p := os.Getenv("GINAPSE_ONNX_PATH"); p != "" {
		os.Setenv("ONNX_PATH", p)
		return nil
	}
	for _, dir := range []string{
		"/usr/lib/x86_64-linux-gnu",
		"/usr/lib/aarch64-linux-gnu",
		"/usr/lib",
		"/usr/local/lib",
	} {
		matches, _ := filepath.Glob(filepath.Join(dir, "libonnxruntime.so*"))
		if len(matches) == 0 {
			continue
		}
		// Prefer the unversioned symlink when present.
		best := matches[0]
		for _, m := range matches {
			if !strings.Contains(filepath.Base(m), ".so.") {
				best = m
				break
			}
		}
		os.Setenv("ONNX_PATH", best)
		return nil
	}
	return fmt.Errorf("libonnxruntime not found; install libonnxruntime (e.g. apt install libonnxruntime1.23) or set GINAPSE_ONNX_PATH")
}

// ensureModelFiles — download from HuggingFace into the cache dir on first
// run; returns the cache dir fastembed-go expects (the parent).
// Default base: <dir-of-binary>/data/models (override GINAPSE_MODELS_DIR) —
// everything the binary caches lives next to the binary, not in $HOME.
func ensureModelFiles() (string, error) {
	base := os.Getenv("GINAPSE_MODELS_DIR")
	if base == "" {
		base = filepath.Join(exeDataDir(), "data", "models")
	}
	modelDir := filepath.Join(base, feModelName)
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		return "", fmt.Errorf("model dir: %w", err)
	}
	for local, remote := range feModelFiles {
		dst := filepath.Join(modelDir, local)
		if st, err := os.Stat(dst); err == nil && st.Size() > 0 {
			continue
		}
		fmt.Fprintf(os.Stderr, "[fastembed] downloading %s → %s\n", remote, dst)
		if err := httpDownload(feHFBase+remote, dst); err != nil {
			return "", fmt.Errorf("download %s: %w", remote, err)
		}
	}
	return base, nil
}

func httpDownload(url, dst string) error {
	// Model files are ~100MB (onnx) — generous budget, but bounded: a hung
	// download must not hang the binary forever (TS has no equivalent;
	// this is bootstrap-only).
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	tmp := dst + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
