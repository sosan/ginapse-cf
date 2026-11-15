// Tests for the InMemoryWorkingMemory port (src/adapters/local/InMemoryWorkingMemory.ts).
package workingmem

import (
	"testing"
	"time"
)

func newTest(t *testing.T) *WorkingMemory {
	t.Helper()
	m := New(30 * 60 * 1000)
	now := time.Now().UnixMilli()
	m.clock = func() int64 { return now }
	return m
}

func TestSetGetDelete(t *testing.T) {
	m := newTest(t)
	m.Set("s1", "k", "v", nil)
	v, ok := m.Get("s1", "k")
	if !ok || v != "v" {
		t.Fatalf("got %v %v", v, ok)
	}
	m.Delete("s1", "k")
	if _, ok := m.Get("s1", "k"); ok {
		t.Fatal("deleted key must be gone")
	}
	// Unknown session → null.
	if _, ok := m.Get("ghost", "k"); ok {
		t.Fatal("unknown session must miss")
	}
}

func TestTTLExpiry(t *testing.T) {
	m := newTest(t)
	base := time.Now().UnixMilli()
	m.clock = func() int64 { return base }
	m.Set("s1", "k", "v", nil) // expires at base + 30min
	m.clock = func() int64 { return base + 30*60*1000 + 1 }
	if _, ok := m.Get("s1", "k"); ok {
		t.Fatal("expired key must miss")
	}
	// Per-entry TTL override.
	m.clock = func() int64 { return base }
	m.Set("s1", "short", "x", int64p(100))
	m.clock = func() int64 { return base + 101 }
	if _, ok := m.Get("s1", "short"); ok {
		t.Fatal("short ttl must expire")
	}
	// Keys() filters expired entries.
	m.clock = func() int64 { return base }
	m.Set("s1", "live", "x", nil)
	keys := m.Keys("s1")
	if len(keys) != 1 || keys[0] != "live" {
		t.Fatalf("keys = %v", keys)
	}
}

func TestContext(t *testing.T) {
	m := newTest(t)
	if m.GetContext("s1") != nil {
		t.Fatal("no context initially")
	}
	m.SetContext("s1", AgentContext{AgentID: "a", Project: "p", SessionID: "s1", StartedAt: 1})
	ctx := m.GetContext("s1")
	if ctx == nil || ctx.Project != "p" {
		t.Fatalf("ctx %+v", ctx)
	}
	// updateContext merges + stamps last_active; nil context is a no-op.
	m.UpdateContext("ghost", map[string]any{"project": "q"}) // no panic
	m.UpdateContext("s1", map[string]any{"project": "q"})
	ctx = m.GetContext("s1")
	if ctx.Project != "q" || ctx.LastActive == nil {
		t.Fatalf("ctx %+v", ctx)
	}
}

func TestStagedSavesAndFlush(t *testing.T) {
	m := newTest(t)
	m.StageSave("s1", map[string]any{"title": "one"})
	m.StageSave("s1", map[string]any{"title": "two"})
	if n := len(m.GetStagedSaves("s1")); n != 2 {
		t.Fatalf("staged = %d", n)
	}
	m.ClearStagedSaves("s1")
	if n := len(m.GetStagedSaves("s1")); n != 0 {
		t.Fatalf("after clear = %d", n)
	}
	m.StageSave("s1", map[string]any{"title": "three"})
	m.SetContext("s1", AgentContext{AgentID: "a", Project: "p", SessionID: "s1", StartedAt: 1})
	res := m.Flush("s1")
	if res.Context == nil || len(res.StagedSaves) != 1 {
		t.Fatalf("flush %+v", res)
	}
	// flush clears the session.
	if m.GetContext("s1") != nil || len(m.GetStagedSaves("s1")) != 0 {
		t.Fatal("flush must clear the session")
	}
	if _, ok := m.Get("s1", "k"); ok {
		t.Fatal("flush must drop kv too")
	}
}

func TestCleanupDropsIdleSessions(t *testing.T) {
	m := newTest(t)
	base := time.Now().UnixMilli()
	m.SetContext("s1", AgentContext{AgentID: "a", Project: "p", SessionID: "s1", StartedAt: base})
	m.Set("s1", "k", "v", nil)

	// advance past 2× TTL from last_active
	m.clock = func() int64 { return base + 2*30*60*1000 + 1 }
	m.cleanup()
	if m.GetContext("s1") != nil {
		t.Fatal("idle session must be dropped by cleanup")
	}
}

func TestTTLOverride(t *testing.T) {
	m := New(1000)
	if m.TTL() != 1000 {
		t.Fatalf("ttl = %d", m.TTL())
	}
}

func int64p(v int64) *int64 { return &v }
