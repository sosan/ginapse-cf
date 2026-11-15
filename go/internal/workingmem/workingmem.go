// Package workingmem — port of src/core/working-memory.ts (IWorkingMemory)
// and src/adapters/local/InMemoryWorkingMemory.ts.
//
// In-memory per-session KV + agent context + staged saves with a default
// 30-minute TTL and a lazy 5-minute sweep. Like TS, the core never calls it
// from the tool surface — it is injected into the core constructor (Fase 5
// CLI wiring will pass it, mirroring entrypoints/local.ts).
package workingmem

import (
	"sync"
	"time"
)

// DefaultTTL — TS DEFAULT_WORKING_MEMORY_TTL = 30 * 60 * 1000.
const DefaultTTL = 30 * 60 * 1000

// AgentContext — TS AgentContext (types.ts).
type AgentContext struct {
	AgentID    string `json:"agentId"`
	Project    string `json:"project"`
	SessionID  string `json:"sessionId"`
	StartedAt  int64  `json:"startedAt"`
	LastActive *int64 `json:"last_active,omitempty"` // set by updateContext
}

// Memory — TS Partial<MemSaveInput> as a staged save (raw JSON shape, keys
// as the caller passed them).
type StagedSave = map[string]any

// FlushResult — TS flush() return shape.
type FlushResult struct {
	Context     *AgentContext `json:"context"`
	StagedSaves []StagedSave  `json:"staged_saves"`
}

// IWorkingMemory — TS interface; *WorkingMemory implements it.
type IWorkingMemory interface {
	Set(sessionID, key string, value any, ttlMs *int64)
	Get(sessionID, key string) (any, bool)
	Delete(sessionID, key string)
	Keys(sessionID string) []string
	SetContext(sessionID string, ctx AgentContext)
	GetContext(sessionID string) *AgentContext
	UpdateContext(sessionID string, patch map[string]any)
	StageSave(sessionID string, input StagedSave)
	GetStagedSaves(sessionID string) []StagedSave
	ClearStagedSaves(sessionID string)
	Flush(sessionID string) FlushResult
	Clear(sessionID string)
	TTL() int64
	// Close — Go extension: stop the background sweeper goroutine (TS
	// relies on GC; Go must not leak the 5-minute ticker per instance).
	Close()
}

type kvEntry struct {
	value     any
	expiresAt int64
}

type sessionData struct {
	kv          map[string]kvEntry
	context     *AgentContext
	stagedSaves []StagedSave
}

// Memory — InMemoryWorkingMemory. Concurrency-safe (TS is single-threaded;
// Go callers may not be).
type WorkingMemory struct {
	mu       sync.Mutex
	sessions map[string]*sessionData
	ttl      int64
	// clock — injectable for tests; time.Now().UnixMilli() by default.
	clock func() int64
	// stop — sweeper shutdown; Close closes it exactly once.
	stop     chan struct{}
	stopOnce sync.Once
}

// New — InMemoryWorkingMemory constructor. Starts the 5-minute sweeper
// goroutine like the TS setInterval; Close() stops it (no goroutine leak
// per construction, unlike a bare `for range t.C`).
func New(ttlMs ...int64) *WorkingMemory {
	ttl := int64(DefaultTTL)
	if len(ttlMs) > 0 {
		ttl = ttlMs[0]
	}
	m := &WorkingMemory{
		sessions: map[string]*sessionData{},
		ttl:      ttl,
		clock:    func() int64 { return time.Now().UnixMilli() },
		stop:     make(chan struct{}),
	}
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				m.cleanup()
			case <-m.stop:
				return
			}
		}
	}()
	return m
}

// Close — stop the background sweeper goroutine. Safe to call multiple
// times; the working memory itself stays usable afterwards (sweeping just
// no longer happens automatically).
func (m *WorkingMemory) Close() { m.stopOnce.Do(func() { close(m.stop) }) }

func (m *WorkingMemory) now() int64 { return m.clock() }

func (m *WorkingMemory) session(id string) *sessionData {
	s, ok := m.sessions[id]
	if !ok {
		s = &sessionData{kv: map[string]kvEntry{}}
		m.sessions[id] = s
	}
	return s
}

// TTL — TS ttlMs().
func (m *WorkingMemory) TTL() int64 { return m.ttl }

// Set — TS set(sid, key, value, ttlMs?).
func (m *WorkingMemory) Set(sid, key string, value any, ttlMs *int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ttl := m.ttl
	if ttlMs != nil {
		ttl = *ttlMs
	}
	m.session(sid).kv[key] = kvEntry{value: value, expiresAt: m.now() + ttl}
}

// Get — TS get(sid, key): expired entries are deleted and return null.
func (m *WorkingMemory) Get(sid, key string) (any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.session(sid)
	e, ok := s.kv[key]
	if !ok {
		return nil, false
	}
	if m.now() > e.expiresAt {
		delete(s.kv, key)
		return nil, false
	}
	return e.value, true
}

// Delete — TS delete(sid, key).
func (m *WorkingMemory) Delete(sid, key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.session(sid).kv, key)
}

// Keys — TS keys(sid): live keys only, in map order (TS spreads a Map —
// insertion order; Go map order is random, acceptable for a set-like result).
func (m *WorkingMemory) Keys(sid string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	out := []string{}
	for k, v := range m.session(sid).kv {
		if v.expiresAt > now {
			out = append(out, k)
		}
	}
	return out
}

// SetContext — TS setContext.
func (m *WorkingMemory) SetContext(sid string, ctx AgentContext) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.session(sid).context = &ctx
}

// GetContext — TS getContext.
func (m *WorkingMemory) GetContext(sid string) *AgentContext {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.session(sid).context
}

// UpdateContext — TS updateContext: merge patch over the existing context
// and bump last_active; no-op when no context was set.
func (m *WorkingMemory) UpdateContext(sid string, patch map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.session(sid)
	if s.context == nil {
		return
	}
	ctx := *s.context
	if v, ok := patch["agentId"].(string); ok {
		ctx.AgentID = v
	}
	if v, ok := patch["project"].(string); ok {
		ctx.Project = v
	}
	if v, ok := patch["sessionId"].(string); ok {
		ctx.SessionID = v
	}
	if v, ok := patch["startedAt"].(int64); ok {
		ctx.StartedAt = v
	}
	if v, ok := patch["startedAt"].(float64); ok {
		ctx.StartedAt = int64(v)
	}
	now := m.now()
	ctx.LastActive = &now
	s.context = &ctx
}

// StageSave — TS stageSave.
func (m *WorkingMemory) StageSave(sid string, input StagedSave) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.session(sid)
	s.stagedSaves = append(s.stagedSaves, input)
}

// GetStagedSaves — TS getStagedSaves: copy.
func (m *WorkingMemory) GetStagedSaves(sid string) []StagedSave {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]StagedSave(nil), m.session(sid).stagedSaves...)
}

// ClearStagedSaves — TS clearStagedSaves.
func (m *WorkingMemory) ClearStagedSaves(sid string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.session(sid).stagedSaves = nil
}

// Flush — TS flush: return {context, staged_saves} and clear the session.
func (m *WorkingMemory) Flush(sid string) FlushResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.session(sid)
	res := FlushResult{
		Context:     s.context,
		StagedSaves: append([]StagedSave(nil), s.stagedSaves...),
	}
	delete(m.sessions, sid)
	return res
}

// Clear — TS clear(sid).
func (m *WorkingMemory) Clear(sid string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, sid)
}

// cleanup — TS _cleanup: drop expired KV entries and sessions idle for
// 2× TTL (context.last_active ?? context.startedAt).
func (m *WorkingMemory) cleanup() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for sid, s := range m.sessions {
		for k, v := range s.kv {
			if v.expiresAt < now {
				delete(s.kv, k)
			}
		}
		if s.context != nil {
			lastActive := s.context.StartedAt
			if s.context.LastActive != nil {
				lastActive = *s.context.LastActive
			}
			if lastActive < now-m.ttl*2 {
				delete(m.sessions, sid)
			}
		}
	}
}
