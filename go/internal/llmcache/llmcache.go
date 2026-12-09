// Package llmcache — semantic/exact cache for decision-engine calls
// (GINAPSE_LLM_CACHE=hash|semantic). Sits in front of any decision.Engine
// (jev, http, heuristic): identical or semantically similar Inputs replay the
// cached Decision instead of calling the engine again.
//
// Storage is a JSON sidecar file (default <dir-of-binary>/data/llm_cache.json,
// SQL table: the five store backends have incompatible DDL dialects
// (ClickHouse has no TEXT), and a cache is ephemeral by nature (TTL + LRU),
// so a file keeps the frozen migrations untouched and works identically on
// every backend. Single-process: in-memory map + write-through, mutex-guarded.
//
// Modes:
//   - hash:     exact key match (sha256 of canonical Input + engine). Zero
//     false positives, no embedding cost.
//   - semantic: hash first, then cosine over stored embeddings of the same
//     engine+task; hit if best score >= Threshold (default 0.95 — high on
//     purpose: a wrong replayed decision is worse than a missed cache hit).
//
// Guardrail (same as jev): Inputs carrying privacy session/redacted are never
// cached nor looked up — Wrap passes them straight to the inner engine.
package llmcache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ginapse-go/internal/core"
	"ginapse-go/internal/decision"
)

// Mode — cache lookup strategy.
type Mode string

const (
	ModeOff      Mode = "off"
	ModeHash     Mode = "hash"
	ModeSemantic Mode = "semantic"
)

// Config — cache behavior. ConfigFromEnv fills it from GINAPSE_LLM_CACHE_*.
type Config struct {
	Mode       Mode
	Threshold  float64       // semantic mode, cosine >= this hits (default 0.95)
	TTL        time.Duration // entry lifetime (default 24h)
	MaxEntries int           // LRU cap (default 1000)
	Path       string        // sidecar JSON file
}

// ConfigFromEnv — GINAPSE_LLM_CACHE (off|hash|semantic), _THRESHOLD (0.95),
// _TTL (24h, Go duration), _MAX (1000), _PATH (default <dir-of-binary>/data/llm_cache.json).
func ConfigFromEnv(defaultDir string) Config {
	cfg := Config{
		Mode:       Mode(strings.ToLower(strings.TrimSpace(os.Getenv("GINAPSE_LLM_CACHE")))),
		Threshold:  0.95,
		TTL:        24 * time.Hour,
		MaxEntries: 1000,
		Path:       filepath.Join(defaultDir, "llm_cache.json"),
	}
	if v := os.Getenv("GINAPSE_LLM_CACHE_THRESHOLD"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			cfg.Threshold = f
		}
	}
	if v := os.Getenv("GINAPSE_LLM_CACHE_TTL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			cfg.TTL = d
		}
	}
	if v := os.Getenv("GINAPSE_LLM_CACHE_MAX"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.MaxEntries = n
		}
	}
	if v := os.Getenv("GINAPSE_LLM_CACHE_PATH"); v != "" {
		cfg.Path = v
	}
	if cfg.Mode == "" {
		cfg.Mode = ModeOff
	}
	return cfg
}

type entry struct {
	Key       string          `json:"key"`
	Engine    string          `json:"engine"`
	Task      string          `json:"task"`
	Embedding []float64       `json:"embedding,omitempty"`
	Response  json.RawMessage `json:"response"`
	CreatedAt int64           `json:"created_at"`
	ExpiresAt int64           `json:"expires_at"`
	Hits      int64           `json:"hits"`
}

// Cache — decision-response cache backed by a JSON sidecar.
type Cache struct {
	mu       sync.Mutex
	cfg      Config
	embedder core.Embedder
	entries  map[string]entry
}

// New — load (or create) the sidecar file, purging expired entries.
func New(cfg Config, embedder core.Embedder) (*Cache, error) {
	if cfg.Path == "" {
		return nil, fmt.Errorf("llmcache: empty path")
	}
	c := &Cache{cfg: cfg, embedder: embedder, entries: map[string]entry{}}
	raw, err := os.ReadFile(cfg.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return nil, fmt.Errorf("llmcache: read %s: %w", cfg.Path, err)
	}
	var list []entry
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("llmcache: decode %s: %w", cfg.Path, err)
	}
	now := time.Now().UnixMilli()
	for _, e := range list {
		if e.ExpiresAt > now {
			c.entries[e.Key] = e
		}
	}
	return c, nil
}

// Key — canonical cache key: sha256 over engine + normalized Input.
func Key(engine string, in decision.Input) string {
	norm := decision.Input{
		Task:       in.Task,
		Query:      strings.TrimSpace(in.Query),
		Candidates: append([]decision.Candidate(nil), in.Candidates...),
		Context:    in.Context,
	}
	sort.Slice(norm.Candidates, func(i, j int) bool { return norm.Candidates[i].ID < norm.Candidates[j].ID })
	body, _ := json.Marshal(struct {
		Engine string         `json:"engine"`
		Input  decision.Input `json:"input"`
	}{engine, norm})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// cacheable — guardrail: session/redacted never enter the cache.
func cacheable(in decision.Input) bool {
	for _, c := range in.Candidates {
		if c.Privacy == "session" || c.Privacy == "redacted" {
			return false
		}
	}
	return true
}

// inputText — text embedded in semantic mode.
func inputText(in decision.Input) string {
	var b strings.Builder
	b.WriteString(string(in.Task))
	b.WriteByte('\n')
	b.WriteString(in.Query)
	for _, c := range in.Candidates {
		b.WriteByte('\n')
		b.WriteString(c.Text)
	}
	return b.String()
}

// Lookup — hash hit first; in semantic mode, cosine over same engine+task
// entries. Returns the cached Decision (Engine rewritten to "<engine>+cache").
func (c *Cache) Lookup(engine string, in decision.Input) (decision.Decision, bool, error) {
	if c.cfg.Mode == ModeOff || !cacheable(in) {
		return decision.Decision{}, false, nil
	}
	now := time.Now().UnixMilli()
	c.mu.Lock()
	defer c.mu.Unlock()

	key := Key(engine, in)
	if e, ok := c.entries[key]; ok && e.ExpiresAt > now {
		e.Hits++
		c.entries[key] = e
		_ = c.flushLocked()
		return decodeDecision(e, engine)
	}
	if c.cfg.Mode != ModeSemantic || c.embedder == nil {
		return decision.Decision{}, false, nil
	}

	vec, err := c.embedder.EmbedQuery(inputText(in), nil)
	if err != nil {
		return decision.Decision{}, false, fmt.Errorf("llmcache: embed query: %w", err)
	}
	best, bestScore := "", -1.0
	for k, e := range c.entries {
		if e.Engine != engine || e.Task != string(in.Task) || e.ExpiresAt <= now || len(e.Embedding) == 0 {
			continue
		}
		if s := cosine(vec, e.Embedding); s > bestScore {
			best, bestScore = k, s
		}
	}
	if best == "" || bestScore < c.cfg.Threshold {
		return decision.Decision{}, false, nil
	}
	e := c.entries[best]
	e.Hits++
	c.entries[best] = e
	_ = c.flushLocked()
	return decodeDecision(e, engine)
}

// Store — persist a Decision under the canonical key (with embedding in
// semantic mode). Evicts LRU (fewest hits, oldest) past MaxEntries.
func (c *Cache) Store(engine string, in decision.Input, d decision.Decision) error {
	if c.cfg.Mode == ModeOff || !cacheable(in) {
		return nil
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	e := entry{
		Key:       Key(engine, in),
		Engine:    engine,
		Task:      string(in.Task),
		Response:  raw,
		CreatedAt: now,
		ExpiresAt: now + c.cfg.TTL.Milliseconds(),
	}
	if c.cfg.Mode == ModeSemantic && c.embedder != nil {
		vec, err := c.embedder.EmbedQuery(inputText(in), nil)
		if err != nil {
			return fmt.Errorf("llmcache: embed store: %w", err)
		}
		e.Embedding = vec
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[e.Key] = e
	if len(c.entries) > c.cfg.MaxEntries {
		keys := make([]string, 0, len(c.entries))
		for k := range c.entries {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := c.entries[keys[i]], c.entries[keys[j]]
			if a.Hits != b.Hits {
				return a.Hits < b.Hits
			}
			return a.CreatedAt < b.CreatedAt
		})
		for _, k := range keys[:len(keys)-c.cfg.MaxEntries] {
			delete(c.entries, k)
		}
	}
	return c.flushLocked()
}

func decodeDecision(e entry, engine string) (decision.Decision, bool, error) {
	var d decision.Decision
	if err := json.Unmarshal(e.Response, &d); err != nil {
		return decision.Decision{}, false, err
	}
	d.Engine = engine + "+cache"
	return d, true, nil
}

// flushLocked — write-through to the sidecar file (best effort).
func (c *Cache) flushLocked() error {
	list := make([]entry, 0, len(c.entries))
	for _, e := range c.entries {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(c.cfg.Path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := c.cfg.Path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.cfg.Path)
}

// Wrap — decision.Engine decorator: cache lookup before inner.Decide, store
// after. Non-cacheable Inputs (session/redacted) bypass the cache entirely.
func Wrap(inner decision.Engine, c *Cache) decision.Engine {
	return &cachedEngine{inner: inner, cache: c}
}

type cachedEngine struct {
	inner decision.Engine
	cache *Cache
}

func (e *cachedEngine) Name() string { return e.inner.Name() }

func (e *cachedEngine) Decide(in decision.Input) (decision.Decision, error) {
	if d, ok, err := e.cache.Lookup(e.inner.Name(), in); err != nil {
		return decision.Decision{}, err
	} else if ok {
		return d, nil
	}
	d, err := e.inner.Decide(in)
	if err != nil {
		return decision.Decision{}, err
	}
	if err := e.cache.Store(e.inner.Name(), in, d); err != nil {
		return decision.Decision{}, fmt.Errorf("llmcache: store: %w", err)
	}
	return d, nil
}

func cosine(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return -1
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return -1
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
