// Tests for Fase 4 lifecycle (lifecycle.go) against a prod-wired store.
package core_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

func newLifecycleCore(t *testing.T) (*core.GinapseCore, *store.Store) {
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
	c := core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{})
	return c, st
}

// makeWeak — insert an observation and force it into the archivable view
// (strength < 0.5 AND saliency < 0.3).
func makeWeak(t *testing.T, st *store.Store, id string, typ core.ObsType, lastAccessed int64, pinned bool) {
	t.Helper()
	obs := core.Observation{
		ID: id, Title: "t-" + id, Type: typ, Content: "c", Scope: "project",
		Project: "p", SessionID: "s", Privacy: "public", ContentHash: id,
		Strength: 0.2, AccessCount: 0, LastAccessed: lastAccessed,
		CreatedAt: lastAccessed, UpdatedAt: lastAccessed,
	}
	if _, err := st.Save(obs); err != nil {
		t.Fatalf("save %s: %v", id, err)
	}
	pin := int64(0)
	if pinned {
		pin = 1
	}
	if err := st.ExecRaw("UPDATE observations SET saliency = 0.2, pinned = ? WHERE id = ?", pin, id); err != nil {
		t.Fatalf("weak %s: %v", id, err)
	}
}

func TestRunDecayJobDecaysAndArchives(t *testing.T) {
	c, st := newLifecycleCore(t)
	now := time.Now().UnixMilli()
	old := now - 30*24*60*60*1000 // 30 days ago

	// access_count 0 → stability = max(log(1)*21, 1) = 1 day → strength ≈ e^-30 ≈ 0
	makeWeak(t, st, "old-disc", "discovery", old, false)
	// fresh access → strength ≈ 1 → updated but not archived
	makeWeak(t, st, "fresh-config", "config", now, false)

	res, err := c.RunDecayJob()
	if err != nil {
		t.Fatalf("RunDecayJob: %v", err)
	}
	if res.Updated != 2 {
		t.Fatalf("updated = %d, want 2 (result %+v)", res.Updated, res)
	}
	if res.Archived != 1 {
		t.Fatalf("archived = %d, want 1", res.Archived)
	}
	if res.Skipped != 0 {
		t.Fatalf("skipped = %d, want 0", res.Skipped)
	}
	o, ok, err := st.GetByID("old-disc")
	if err != nil || !ok {
		t.Fatalf("get old-disc: %v %v", ok, err)
	}
	if o.ArchivedAt == nil {
		t.Fatal("old-disc should be archived")
	}
	fresh, _, _ := st.GetByID("fresh-config")
	if fresh.ArchivedAt != nil {
		t.Fatal("fresh-config should not be archived")
	}
	if fresh.Strength <= 0.9 || fresh.Strength > 1 {
		t.Fatalf("fresh strength = %f, want ~1", fresh.Strength)
	}
}

func TestRunDecayJobDecaysRelations(t *testing.T) {
	c, st := newLifecycleCore(t)
	now := time.Now().UnixMilli()
	old := now - 30*24*60*60*1000
	makeWeak(t, st, "rel-src", "discovery", old, false)
	makeWeak(t, st, "rel-dst", "discovery", old, false)
	if err := st.SaveRelation(core.Relation{
		SourceID: "rel-src", TargetID: "rel-dst", Type: "related",
		Strength: 1.0, Evidence: "test", CreatedAt: old, Provenance: "USER", Confidence: 1,
	}); err != nil {
		t.Fatal(err)
	}
	res, err := c.RunDecayJob()
	if err != nil {
		t.Fatalf("RunDecayJob: %v", err)
	}
	if res.RelationsDecayed == 0 {
		t.Fatalf("relations_decayed = 0, result %+v", res)
	}
	rels, err := st.GetRelations("rel-src")
	if err != nil || len(rels) == 0 {
		t.Fatalf("GetRelations: %v %d", err, len(rels))
	}
	if rels[0].Strength >= 1.0 || rels[0].Strength < core.RelationDecayFactor-1e-9 {
		t.Fatalf("relation strength = %f, want ~%f", rels[0].Strength, core.RelationDecayFactor)
	}
}

// Pinned observations never reach the job: the archivable view filters
// pinned = 0 — same net effect as the TS prod path (and TS local crashes at
// getWeak before it could ever observe pinned rows).
func TestRunDecayJobPinnedImmune(t *testing.T) {
	c, st := newLifecycleCore(t)
	old := time.Now().UnixMilli() - 30*24*60*60*1000
	makeWeak(t, st, "pinned-old", "discovery", old, true)
	makeWeak(t, st, "unpinned-old", "discovery", old, false)

	res, err := c.RunDecayJob()
	if err != nil {
		t.Fatalf("RunDecayJob: %v", err)
	}
	if res.Updated != 1 || res.Archived != 1 {
		t.Fatalf("want updated=1 archived=1, got %+v", res)
	}
	o, _, _ := st.GetByID("pinned-old")
	if o.ArchivedAt != nil || o.Strength != 0.2 {
		t.Fatalf("pinned obs must be untouched: %+v", o)
	}
}

func TestMemSessionKeepAlive(t *testing.T) {
	c, st := newLifecycleCore(t)
	before := time.Now().UnixMilli()
	// Unknown session → nil.
	res, err := c.MemSessionKeepAlive("ghost")
	if err != nil || res != nil {
		t.Fatalf("unknown session: %+v %v", res, err)
	}
	if err := st.SaveSession(core.Session{ID: "ka-1", Project: "p", StartedAt: 1}); err != nil {
		t.Fatalf("saveSession: %v", err)
	}
	res, err = c.MemSessionKeepAlive("ka-1")
	if err != nil {
		t.Fatalf("keepalive: %v", err)
	}
	if res == nil {
		t.Fatal("want non-nil result")
	}
	after := time.Now().UnixMilli()
	if res.ExpiresAt < before+core.SessionKeepAliveTTL || res.ExpiresAt > after+core.SessionKeepAliveTTL {
		t.Fatalf("expires_at %d not in [%d, %d]", res.ExpiresAt, before+core.SessionKeepAliveTTL, after+core.SessionKeepAliveTTL)
	}
}

func TestMemSessionEndCompress(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	st, err := store.Open(dbPath, store.SchemaSQL)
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
	c := core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{})

	if err := st.SaveSession(core.Session{ID: "ce-1", Project: "p", StartedAt: 1}); err != nil {
		t.Fatalf("saveSession: %v", err)
	}
	// 12 observations in the session (stub scheduler runs inline).
	for i := 0; i < 12; i++ {
		if _, err := c.MemSave(core.MemSaveInput{
			Title: "obs-" + string(rune('a'+i)), Type: "learning",
			Content: "regular content line", Project: "p", SessionID: "ce-1",
		}); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}
	compress := true
	if err := c.MemSessionEndObj(core.MemSessionEndInput{SessionID: "ce-1", Compress: &compress}); err != nil {
		t.Fatalf("session end: %v", err)
	}
	timeline, err := st.Timeline("ce-1")
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	live := 0
	for _, o := range timeline {
		if o.ArchivedAt == nil {
			live++
		}
	}
	if live != 10 { // keepRounds default = 10
		t.Fatalf("live observations = %d, want 10", live)
	}

	// compressed_blob landed in session_ext (read via a second connection —
	// Store exposes no raw query; the file is the source of truth).
	reader, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("reader open: %v", err)
	}
	defer reader.Close()
	var blob string
	if err := reader.QueryRow("SELECT compressed_blob FROM session_ext WHERE session_id = 'ce-1'").Scan(&blob); err != nil {
		t.Fatalf("session_ext read: %v", err)
	}
	if blob == "" {
		t.Fatal("compressed_blob must be recorded")
	}
}
