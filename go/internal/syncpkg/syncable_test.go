// syncpkg tests — export/import roundtrip between two independent nodes,
// conflict resolution, incremental since, checksum stability.
package syncpkg

import (
	"path/filepath"
	"testing"

	"ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

func newNode(t *testing.T) (*store.Store, core.Vectors, core.Embedder) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "node.db"), store.SchemaSQL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}
}

func newSyncable(t *testing.T) *Syncable {
	t.Helper()
	st, vec, emb := newNode(t)
	sy, err := NewSyncable(st, vec, emb)
	if err != nil {
		t.Fatalf("NewSyncable: %v", err)
	}
	return sy
}

func saveObs(t *testing.T, sy *Syncable, id, title, content string, updatedAt int64) core.Observation {
	t.Helper()
	obs := core.Observation{
		ID: id, Title: title, Type: "learning", Content: content,
		Scope: "project", Project: "p", SessionID: "s",
		Privacy: "public", ContentHash: core.HashObservation(title, "learning", content, "project"),
		Strength: 1.0, CreatedAt: updatedAt, UpdatedAt: updatedAt,
	}
	if _, err := sy.store.Save(obs); err != nil {
		t.Fatalf("save: %v", err)
	}
	return obs
}

func TestNodeIDPersistsAcrossSyncables(t *testing.T) {
	st, vec, emb := newNode(t)
	a, err := NewSyncable(st, vec, emb)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewSyncable(st, vec, emb)
	if err != nil {
		t.Fatal(err)
	}
	if a.nodeID == "" || a.nodeID != b.nodeID {
		t.Fatalf("node id not persisted: %q vs %q", a.nodeID, b.nodeID)
	}
}

func TestManifestChecksumStableAndCounted(t *testing.T) {
	sy := newSyncable(t)
	m1, err := sy.Manifest()
	if err != nil {
		t.Fatal(err)
	}
	saveObs(t, sy, "obs_a", "t1", "c1", 1000)
	m2, _ := sy.Manifest()
	if m1.ObsCount != 0 || m2.ObsCount != 1 {
		t.Fatalf("counts: %d → %d", m1.ObsCount, m2.ObsCount)
	}
	if m2.Checksum == "" || m2.Checksum == m1.Checksum {
		t.Fatalf("checksum should change with new obs: %q %q", m1.Checksum, m2.Checksum)
	}
	if len(m2.Checksum) != 16 {
		t.Fatalf("checksum must be 16 hex chars: %q", m2.Checksum)
	}
}

func TestExportImportRoundtripNewObs(t *testing.T) {
	from := newSyncable(t)
	to := newSyncable(t)
	saveObs(t, from, "obs_1", "title", "content one", 1000)

	chunk, err := from.ExportChunk(0, core.VectorSyncReEmbed)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunk.Observations) != 1 || len(chunk.DecayState) != 1 || len(chunk.Vectors) != 0 {
		t.Fatalf("chunk shape: obs=%d decay=%d vectors=%d", len(chunk.Observations), len(chunk.DecayState), len(chunk.Vectors))
	}
	// Re-embed strategy → no vector entries on the wire.
	if chunk.Strategy != core.VectorSyncReEmbed {
		t.Fatalf("strategy: %s", chunk.Strategy)
	}

	res, err := to.ImportChunk(chunk)
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 1 || res.Skipped != 0 || len(res.Conflicts) != 0 {
		t.Fatalf("result: %+v", res)
	}
	// Receiver has the observation, re-embedded into its own vector store.
	got, ok, err := to.store.GetByID("obs_1")
	if err != nil || !ok || got.Content != "content one" {
		t.Fatalf("imported obs: ok=%v err=%v", ok, err)
	}

	// Second export after a sync updates last_sync_at → incremental (empty).
	if _, err := from.ImportChunk(chunk); err != nil { // record sync locally
		t.Fatal(err)
	}
	m, _ := from.Manifest()
	chunk2, err := from.ExportChunk(m.LastSyncAt, core.VectorSyncReEmbed)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunk2.Observations) != 0 {
		t.Fatalf("incremental export should be empty, got %d", len(chunk2.Observations))
	}
}

func TestImportSkipsIdenticalAndMergesDecay(t *testing.T) {
	from := newSyncable(t)
	to := newSyncable(t)
	a := saveObs(t, from, "obs_x", "t", "same content", 1000)
	saveObs(t, to, "obs_x", "t", "same content", 1000)

	// Bump remote decay state (more accesses, higher strength than local 1.0).
	chunk, _ := from.ExportChunk(0, core.VectorSyncSkip)
	chunk.DecayState[0].AccessCount = 7
	chunk.DecayState[0].Strength = 1.2

	res, err := to.ImportChunk(chunk)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || res.Imported != 0 {
		t.Fatalf("identical content must skip: %+v", res)
	}
	got, _, _ := to.store.GetByID("obs_x")
	if got.AccessCount != 7 || got.Strength != 1.2 {
		t.Fatalf("decay merge failed: access=%d strength=%f", got.AccessCount, got.Strength)
	}
	_ = a
}

func TestConflictResolutionRevisionThenTime(t *testing.T) {
	sy := newSyncable(t)
	local := &core.Observation{ID: "o", RevisionCnt: 2, UpdatedAt: 100}
	remote := &core.Observation{ID: "o", RevisionCnt: 3, UpdatedAt: 50}
	if r := sy.ResolveConflict(local, remote); r.Winner != "remote" {
		t.Fatalf("higher remote revision must win: %+v", r)
	}
	local2 := &core.Observation{ID: "o", RevisionCnt: 2, UpdatedAt: 100}
	remote2 := &core.Observation{ID: "o", RevisionCnt: 2, UpdatedAt: 200}
	if r := sy.ResolveConflict(local2, remote2); r.Winner != "remote" {
		t.Fatalf("tie → newer updated_at wins: %+v", r)
	}
	remote3 := &core.Observation{ID: "o", RevisionCnt: 2, UpdatedAt: 100}
	if r := sy.ResolveConflict(local2, remote3); r.Winner != "local" {
		t.Fatalf("full tie → local: %+v", r)
	}
}

func TestImportConflictRemoteWins(t *testing.T) {
	from := newSyncable(t)
	to := newSyncable(t)
	// Same id, different content: local revision 1, remote revision 5.
	saveObs(t, to, "obs_c", "local title", "local content", 1000)
	saveObs(t, from, "obs_c", "remote title", "remote content", 2000)
	// revision_count differs: bump remote via chunk.
	chunk, _ := from.ExportChunk(0, core.VectorSyncSkip)
	chunk.Observations[0].RevisionCnt = 5

	res, err := to.ImportChunk(chunk)
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 1 || len(res.Conflicts) != 1 {
		t.Fatalf("remote-wins conflict: %+v", res)
	}
	got, _, _ := to.store.GetByID("obs_c")
	if got.Content != "remote content" {
		t.Fatalf("remote should have won: %q", got.Content)
	}
	if got.RevisionCnt != 5 {
		t.Fatalf("revision carried over: %d", got.RevisionCnt)
	}
}

func TestExportExcludesDeleted(t *testing.T) {
	sy := newSyncable(t)
	saveObs(t, sy, "obs_d", "t", "c", 1000)
	if err := sy.store.Delete("obs_d", false); err != nil { // soft delete
		t.Fatal(err)
	}
	chunk, _ := sy.ExportChunk(0, core.VectorSyncSkip)
	if len(chunk.Observations) != 0 {
		t.Fatalf("deleted obs must not sync: %d", len(chunk.Observations))
	}
}

func TestSharedModelStrategyPlaceholderVectors(t *testing.T) {
	sy := newSyncable(t)
	saveObs(t, sy, "obs_v", "t", "c", 1000)
	chunk, err := sy.ExportChunk(0, core.VectorSyncSharedModel)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunk.Vectors) != 1 || chunk.Vectors[0].ObsID != "obs_v" {
		t.Fatalf("shared-model must emit placeholder entries: %+v", chunk.Vectors)
	}
	// Placeholder (empty embeddings) → receiver re-embeds, no panic.
	to := newSyncable(t)
	res, err := to.ImportChunk(chunk)
	if err != nil || res.Imported != 1 {
		t.Fatalf("import with placeholders: %+v err=%v", res, err)
	}
}
