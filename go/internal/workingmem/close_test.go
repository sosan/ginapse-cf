package workingmem

import (
	"runtime"
	"testing"
	"time"
)

// Close must stop the sweeper goroutine — before this fix every New() leaked
// one ticker goroutine forever (fuga por construcción).
func TestCloseStopsSweeper(t *testing.T) {
	before := runtime.NumGoroutine()
	for i := 0; i < 20; i++ {
		m := New()
		m.Set("s", "k", "v", nil)
		m.Close()
	}
	// Give the goroutines time to exit.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: before=%d after=%d", before, runtime.NumGoroutine())
}

// Close is idempotent and the memory stays usable afterwards.
func TestCloseIdempotentAndUsable(t *testing.T) {
	m := New(60_000)
	m.Close()
	m.Close() // must not panic (sync.Once)
	m.Set("s", "k", "v", nil)
	if v, ok := m.Get("s", "k"); !ok || v != "v" {
		t.Fatalf("usable after Close: %v %v", v, ok)
	}
}
