//go:build duckdb

package store

import (
	"os"
	"path/filepath"
	"testing"

	"ginapse-go/internal/core"
)

func openTestDuckDB(t *testing.T) DuckDBBackend {
	t.Helper()
	backend, err := OpenDuckDB(DuckDBConfig{Path: filepath.Join(t.TempDir(), "test.duckdb")})
	if err != nil {
		t.Fatalf("OpenDuckDB: %v", err)
	}
	t.Cleanup(func() { _ = backend.Close() })
	return backend
}

func testObs(id, title, content string) core.Observation {
	return core.Observation{
		ID: id, Title: title, Type: "discovery", Content: content,
		Scope: "project", Project: "p1", SessionID: "s1", Privacy: "public",
		ContentHash: "hash-" + id, Strength: 0.8,
	}
}

func TestDuckDBStoreCRUD(t *testing.T) {
	s := openTestDuckDB(t)

	res, err := s.Save(testObs("o1", "DuckDB backend", "embedded duckdb single file store"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if res.ID != "o1" {
		t.Fatalf("Save id = %q, want o1", res.ID)
	}

	got, ok, err := s.GetByID("o1")
	if err != nil || !ok {
		t.Fatalf("GetByID: ok=%v err=%v", ok, err)
	}
	if got.Title != "DuckDB backend" || got.ContentHash != "hash-o1" {
		t.Fatalf("GetByID mismatch: %+v", got)
	}

	if err := s.Update("o1", map[string]any{"title": "renamed"}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, _, _ = s.GetByID("o1")
	if got.Title != "renamed" {
		t.Fatalf("after Update title = %q", got.Title)
	}

	// LIKE search: both terms must match title/content.
	hits, err := s.Search("renamed duckdb", core.SearchOpts{Limit: 10})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 1 || hits[0].Obs.ID != "o1" {
		t.Fatalf("Search hits = %+v", hits)
	}
	if hits[0].Score < 1 {
		t.Fatalf("Search score = %v", hits[0].Score)
	}
	hits, _ = s.Search("nonexistentterm", core.SearchOpts{Limit: 10})
	if len(hits) != 0 {
		t.Fatalf("Search no-match hits = %d", len(hits))
	}
	hits, _ = s.Search("*", core.SearchOpts{Limit: 10})
	if len(hits) != 1 {
		t.Fatalf("searchAll hits = %d", len(hits))
	}

	// Sessions.
	agent := "test"
	if err := s.SaveSession(core.Session{ID: "s1", Project: "p1", Agent: &agent}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	sess, ok, err := s.GetSession("s1")
	if err != nil || !ok || sess.Project != "p1" {
		t.Fatalf("GetSession: %+v ok=%v err=%v", sess, ok, err)
	}

	// Relations.
	if err := s.SaveRelation(core.Relation{SourceID: "o1", TargetID: "o2", Type: "related", Strength: 0.9}); err != nil {
		t.Fatalf("SaveRelation: %v", err)
	}
	rels, err := s.GetRelations("o1")
	if err != nil || len(rels) != 1 {
		t.Fatalf("GetRelations: %v %d", err, len(rels))
	}

	// Beliefs.
	if err := s.SaveBelief(core.Belief{ID: "b1", Project: "p1", Statement: "duckdb works", Confidence: 0.9, EvidenceIDs: []string{"o1"}}); err != nil {
		t.Fatalf("SaveBelief: %v", err)
	}
	if err := s.UpdateBelief("b1", map[string]any{"confidence": 0.95, "evidence_ids": []string{"o1", "o2"}}); err != nil {
		t.Fatalf("UpdateBelief: %v", err)
	}
	b, ok, err := s.GetBelief("b1")
	if err != nil || !ok || b.Confidence != 0.95 || len(b.EvidenceIDs) != 2 {
		t.Fatalf("GetBelief: %+v ok=%v err=%v", b, ok, err)
	}

	// Stats.
	stats, err := s.Stats(nil)
	if err != nil || stats.TotalObservations != 1 || stats.TotalSessions != 1 || stats.TotalRelations != 1 {
		t.Fatalf("Stats: %+v err=%v", stats, err)
	}

	// Soft delete hides from search; hard delete removes.
	if err := s.Delete("o1", false); err != nil {
		t.Fatalf("Delete soft: %v", err)
	}
	hits, _ = s.Search("*", core.SearchOpts{Limit: 10})
	if len(hits) != 0 {
		t.Fatalf("after soft delete hits = %d", len(hits))
	}
	if err := s.Delete("o1", true); err != nil {
		t.Fatalf("Delete hard: %v", err)
	}
	if _, ok, _ := s.GetByID("o1"); ok {
		t.Fatal("after hard delete GetByID still found")
	}
}

// DuckIR activado: si la extensión carga usa FLOAT[3] + DUCKIR_VSS; si no
// (sin red / plataforma sin build) cae a DOUBLE[] + scan exacto. En ambos
// casos insert/query/threshold deben funcionar igual.
func TestDuckDBVectorsWithDuckIR(t *testing.T) {
	s, err := OpenDuckDB(DuckDBConfig{Path: t.TempDir() + "/t.db", Dims: 3, DuckIR: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v := s.Vectors()
	if err := v.Insert("o1", core.EmbeddingMap{Root: []float64{1, 0, 0}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := v.Insert("o2", core.EmbeddingMap{Root: []float64{0, 1, 0}}); err != nil {
		t.Fatalf("Insert o2: %v", err)
	}
	matches, err := v.Query([]float64{1, 0, 0}, "root", 10, 0, false)
	if err != nil || len(matches) != 2 || matches[0].ID != "o1" || matches[0].Score < 0.99 {
		t.Fatalf("Query matches = %+v err=%v", matches, err)
	}
	matches, err = v.Query([]float64{1, 0, 0}, "root", 10, 0.5, true)
	if err != nil || len(matches) != 1 || matches[0].ID != "o1" {
		t.Fatalf("Query threshold matches = %+v err=%v", matches, err)
	}
}

func TestDuckDBVectors(t *testing.T) {
	s := openTestDuckDB(t)
	v := s.Vectors()

	emb := core.EmbeddingMap{
		Root:   []float64{1, 0, 0},
		Room:   []float64{1, 0, 0},
		Drawer: []float64{0, 1, 0},
	}
	if err := v.Insert("o1", emb); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := v.Insert("o2", core.EmbeddingMap{Root: []float64{0, 1, 0}}); err != nil {
		t.Fatalf("Insert o2: %v", err)
	}

	matches, err := v.Query([]float64{1, 0, 0}, "root", 10, 0, false)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(matches) != 2 || matches[0].ID != "o1" || matches[0].Score < 0.99 {
		t.Fatalf("Query matches = %+v", matches)
	}

	// Threshold filters out the orthogonal vector.
	matches, err = v.Query([]float64{1, 0, 0}, "root", 10, 0.5, true)
	if err != nil || len(matches) != 1 || matches[0].ID != "o1" {
		t.Fatalf("Query threshold matches = %+v err=%v", matches, err)
	}

	// Level filter: drawer level only has o1.
	matches, _ = v.Query([]float64{1, 0, 0}, "drawer", 10, 0, false)
	if len(matches) != 1 || matches[0].ID != "o1" {
		t.Fatalf("Query drawer = %+v", matches)
	}

	if err := v.Delete([]string{"o1"}); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	matches, _ = v.Query([]float64{1, 0, 0}, "root", 10, 0, false)
	if len(matches) != 1 || matches[0].ID != "o2" {
		t.Fatalf("after Delete matches = %+v", matches)
	}
}

func TestDuckDBVectorMetaAndStaleDims(t *testing.T) {
	s := openTestDuckDB(t)

	ver, err := s.EmbedderVersion()
	if err != nil || ver != "" {
		t.Fatalf("EmbedderVersion empty: %q err=%v", ver, err)
	}
	if err := s.SetEmbedderVersion("bge-base-en-v1.5"); err != nil {
		t.Fatalf("SetEmbedderVersion: %v", err)
	}
	ver, _ = s.EmbedderVersion()
	if ver != "bge-base-en-v1.5" {
		t.Fatalf("EmbedderVersion = %q", ver)
	}

	v := s.Vectors()
	_ = v.Insert("a", core.EmbeddingMap{Root: []float64{1, 0}})
	_ = v.Insert("b", core.EmbeddingMap{Root: []float64{1, 0, 0}})
	stale, err := s.StaleDimsIDs(3)
	if err != nil || len(stale) != 1 || stale[0] != "a" {
		t.Fatalf("StaleDimsIDs(3) = %v err=%v", stale, err)
	}
}

func TestDefaultDuckDBPath(t *testing.T) {
	t.Setenv("DUCKDB_PATH", "/tmp/custom.duckdb")
	if got := DefaultDuckDBPath(); got != "/tmp/custom.duckdb" {
		t.Fatalf("DUCKDB_PATH override = %q", got)
	}
	t.Setenv("DUCKDB_PATH", "")
	got := DefaultDuckDBPath()
	if got == "" || got == "ginapse.duckdb" {
		t.Fatalf("default path should be <exe-dir>/data/ginapse.duckdb, got %q", got)
	}
	// QDR: el path cuelga del ejecutable, no del cwd
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	want := filepath.Join(filepath.Dir(exe), "data", "ginapse.duckdb")
	if got != want {
		t.Fatalf("default = %q, want <exe-dir>/data/ginapse.duckdb = %q", got, want)
	}
	// cambiar el cwd no debe alterar el resultado
	cwd, _ := os.Getwd()
	t.Chdir(t.TempDir())
	if got2 := DefaultDuckDBPath(); got2 != got {
		t.Fatalf("cwd cambió el path: %q → %q", got, got2)
	}
	_ = cwd
}
