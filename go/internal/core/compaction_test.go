// Tests for compaction.go — MemoryExtractor regexes + compactProject /
// compactSession against a prod-wired store.
package core_test

import (
	"path/filepath"
	"testing"
	"time"

	"ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

func TestMemoryExtractorCategories(t *testing.T) {
	ex := core.MemoryExtractor{}
	cases := []struct {
		line     string
		category string
		typ      core.ObsType
	}{
		{"Decision: use SQLite with FTS5", "decision", "decision"},
		{"decided to defer the rewrite", "decision", "decision"},
		{"we should choose the cheapest option", "decision", "decision"},
		{"Learning: FTS5 tokens differ", "learning", "learning"},
		{"learned that better-sqlite3 binds undefined as NULL", "learning", "learning"},
		{"Pattern: always pin critical beliefs", "pattern", "pattern"},
		{"always run the parity suite before tagging", "pattern", "pattern"},
		{"Gotcha: session columns are missing locally", "gotcha", "bugfix"},
		{"Pitfall: wildcard queries error", "gotcha", "bugfix"},
		{"edge case in the sanitizer", "gotcha", "bugfix"},
		{"Question: should we archive relations?", "question", "discovery"},
		{"how does the beam width scale?", "question", "discovery"},
		{"Reference: RFC-2119", "reference", "config"},
		{"http://example.com/spec", "reference", "config"},
		{"Action: port the CLI", "action", "discovery"},
		{"todo: finish phase 5", "action", "discovery"},
		{"next: release", "action", "discovery"},
		{"Observation: build is slow", "observation", "discovery"},
		{"observed a flaky test", "observation", "discovery"},
		{"random prose without a category", "", ""},
		{"", "", ""},
	}
	for _, tc := range cases {
		mem := ex.Extract(tc.line)
		if tc.category == "" {
			if len(mem) != 0 {
				t.Fatalf("%q: expected no category, got %+v", tc.line, mem)
			}
			continue
		}
		if len(mem) != 1 {
			t.Fatalf("%q: expected 1 memory, got %d", tc.line, len(mem))
		}
		if mem[0].Category != tc.category {
			t.Fatalf("%q: category %q, want %q", tc.line, mem[0].Category, tc.category)
		}
		if mem[0].Type != tc.typ {
			t.Fatalf("%q: type %q, want %q", tc.line, mem[0].Type, tc.typ)
		}
		// content == input only for prefix-less lines; prefixed ones are
		// stripped (covered by TestMemoryExtractorStripPrefix).
	}
}

// Prefix stripping: "Decision: use X" → content "use X".
func TestMemoryExtractorStripPrefix(t *testing.T) {
	ex := core.MemoryExtractor{}
	mem := ex.Extract("decision: use SQLite")
	if len(mem) != 1 || mem[0].Content != "use SQLite" {
		t.Fatalf("got %+v", mem)
	}
	if mem[0].Title != "use SQLite" {
		t.Fatalf("title %q", mem[0].Title)
	}
}

func newCompactionCore(t *testing.T) (*core.GinapseCore, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"), store.SchemaSQL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatalf("EnsureProdSchema: %v", err)
	}
	if err := st.EnsureSessionExt(); err != nil {
		t.Fatalf("EnsureSessionExt: %v", err)
	}
	return core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{}), st
}

func TestCompactProject(t *testing.T) {
	c, st := newCompactionCore(t)
	now := time.Now().UnixMilli()
	old := now - 60*24*60*60*1000 // 60 days ago (ageDays default 30)

	seed := func(id, title, content, project string, createdAt, accessCount int64, archived bool) {
		t.Helper()
		obs := core.Observation{
			ID: id, Title: title, Type: "learning", Content: content, Scope: "project",
			Project: project, SessionID: "s", Privacy: "public", ContentHash: id,
			Strength: 1, AccessCount: accessCount, LastAccessed: now,
			CreatedAt: createdAt, UpdatedAt: createdAt,
		}
		if archived {
			a := now
			obs.ArchivedAt = &a
		}
		if _, err := st.Save(obs); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}

	// NOTE: seed content carries NO "Learning:" prefix on purpose — two
	// prefixed lines both classify as "learning" (same topic_key) and hit the
	// shared UNIQUE(topic_key, project, scope) index, exactly like TS prod.
	seed("old", "old memory", "decided to keep the old design", "p", old, 0, false)
	seed("noaccess", "never accessed", "always check the parity suite", "p", now, 0, false)
	seed("hot", "hot memory", "Learning: keep me", "p", now, 5, false)
	seed("archived", "already archived", "Learning: gone", "p", old, 0, true)

	res, err := c.MemCompactProject("p", core.CompactionOptions{})
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	// candidates: old (created < cutoff), noaccess (access_count 0); hot and
	// archived excluded → archived=2.
	if res.Archived != 2 {
		t.Fatalf("archived = %d, want 2 (result %+v)", res.Archived, res)
	}
	// "Learning: decided to keep…" → decision line; "always…" → pattern.
	if res.Extracted != 2 {
		t.Fatalf("extracted = %d, want 2 (blob=%q)", res.Extracted, res.CompressedBlob)
	}
	for _, id := range []string{"old", "noaccess"} {
		o, _, _ := st.GetByID(id)
		if o.ArchivedAt == nil {
			t.Fatalf("%s should be archived", id)
		}
	}
	hot, _, _ := st.GetByID("hot")
	if hot.ArchivedAt != nil {
		t.Fatal("hot must survive")
	}
	// Extracted memories saved as fresh observations with compressed/<cat>
	// topic_key. Their content hashes must resolve via FindByHash.
	hDecision := core.HashObservation("decided to keep the old design", "decision", "decided to keep the old design", "project")
	if _, ok, _ := st.FindByHash(hDecision, "p", 0); !ok {
		t.Fatal("extracted decision memory not found by hash")
	}
	hPattern := core.HashObservation("always check the parity suite", "pattern", "always check the parity suite", "project")
	o, ok, err := st.FindByHash(hPattern, "p", 0)
	if err != nil || !ok {
		t.Fatalf("extracted pattern memory not found: %v %v", ok, err)
	}
	if o.TopicKey == nil || *o.TopicKey != "compressed/pattern" || o.Agent == nil || *o.Agent != "memory-extractor" {
		t.Fatalf("extracted obs shape: %+v topic=%v agent=%v", o, o.TopicKey, o.Agent)
	}
}

func TestMaybeCompactThreshold(t *testing.T) {
	c, st := newCompactionCore(t)
	now := time.Now().UnixMilli()
	// threshold 1000 default → single observation → nil.
	obs := core.Observation{ID: "one", Title: "one", Type: "learning", Content: "c",
		Scope: "project", Project: "p", SessionID: "s", Privacy: "public",
		ContentHash: "one", Strength: 1, LastAccessed: now, CreatedAt: now, UpdatedAt: now}
	if _, err := st.Save(obs); err != nil {
		t.Fatalf("seed: %v", err)
	}
	res, err := c.MemMaybeCompactProject("p", core.CompactionOptions{})
	if err != nil || res != nil {
		t.Fatalf("want nil, got %+v %v", res, err)
	}
	// threshold 0 with 1 observation → compacts (non-nil).
	res, err = c.MemMaybeCompactProject("p", core.CompactionOptions{Threshold: int64p(0)})
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if res == nil {
		t.Fatal("want non-nil result with threshold 0")
	}
}

func int64p(v int64) *int64 { return &v }

// saveExtractedMemories dedup: a second compaction pass over equivalent
// content reinforces the existing extracted memory instead of duplicating it.
func TestSaveExtractedMemoriesDedup(t *testing.T) {
	c, st := newCompactionCore(t)
	now := time.Now().UnixMilli()
	old := now - 60*24*60*60*1000
	seed := func(id string, createdAt int64) {
		t.Helper()
		obs := core.Observation{
			ID: id, Title: id, Type: "learning",
			Content: "Decision: use SQLite", Scope: "project",
			Project: "p", SessionID: "s", Privacy: "public", ContentHash: id,
			Strength: 1, LastAccessed: now, CreatedAt: createdAt, UpdatedAt: createdAt,
		}
		if _, err := st.Save(obs); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}

	seed("first", old)
	if _, err := c.MemCompactProject("p", core.CompactionOptions{}); err != nil {
		t.Fatalf("compact1: %v", err)
	}
	// The extracted decision memory now exists; find it via its hash.
	h := core.HashObservation("use SQLite", "decision", "use SQLite", "project")
	first, ok, err := st.FindByHash(h, "p", 0)
	if err != nil || !ok {
		t.Fatalf("first extracted memory: %v %v", ok, err)
	}
	// Bump its access_count so the re-compaction doesn't treat it as a
	// candidate (TS extracted memories with access_count 0 stay candidates —
	// a faithful pathology we don't want inside this dedup assertion).
	if err := st.Update(first.ID, map[string]any{"access_count": 1, "last_accessed": now}); err != nil {
		t.Fatalf("bump: %v", err)
	}

	// Same content again → dedup path: reinforce, no new row.
	seed("second", now)
	if _, err := c.MemCompactProject("p", core.CompactionOptions{}); err != nil {
		t.Fatalf("compact2: %v", err)
	}
	again, ok, err := st.FindByHash(h, "p", 0)
	if err != nil || !ok {
		t.Fatalf("dedup lookup: %v %v", ok, err)
	}
	if again.ID != first.ID {
		t.Fatalf("dedup must reuse the existing memory: %s vs %s", again.ID, first.ID)
	}
	if again.AccessCount == 0 {
		t.Fatal("reinforce should have bumped access_count")
	}
}
