package main

import (
	"fmt"
	"os"
	"path/filepath"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/decision"
	"ginapse-go/internal/llmcache"
)

// buildDecisionEngine — decision.NewFromEnv() optionally wrapped in the
// llmcache (GINAPSE_LLM_CACHE=hash|semantic; default off). The cache is a
// JSON sidecar (default <dir-of-binary>/data/llm_cache.json, override
// GINAPSE_LLM_CACHE_PATH) so it works identically on every store backend.
// Cache keys include the engine name, so jev/http/heuristic never share
// entries. session/redacted inputs bypass the cache (same guardrail as jev).
func buildDecisionEngine(embedder core.Embedder) decision.Engine {
	eng := decision.NewFromEnv()
	cfg := llmcache.ConfigFromEnv(defaultDataDir())
	if cfg.Mode == llmcache.ModeOff {
		return eng
	}
	cache, err := llmcache.New(cfg, embedder)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[ginapse-go] llm cache disabled: %v\n", err)
		return eng
	}
	fmt.Fprintf(os.Stderr, "[ginapse-go] llm cache on: mode=%s threshold=%.2f ttl=%s path=%s\n",
		cfg.Mode, cfg.Threshold, cfg.TTL, cfg.Path)
	return llmcache.Wrap(eng, cache)
}

// defaultDataDir — data/ folder next to the binary (same convention as
// DefaultDuckDBPath): <dir-of-binary>/data.
func defaultDataDir() string {
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		return filepath.Join(filepath.Dir(exe), "data")
	}
	return "data"
}
