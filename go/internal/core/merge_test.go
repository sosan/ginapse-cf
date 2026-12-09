package core_test

import (
	"testing"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

func newTestCore(t *testing.T) (*core.GinapseCore, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir()+"/test.db", store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{}), st
}

func seedObs(t *testing.T, st *store.Store, id, project, content string) {
	t.Helper()
	now := int64(1700000000000)
	if _, err := st.Save(core.Observation{
		ID: id, Title: "t " + id, Type: "discovery", Content: content,
		Project: project, Scope: "project", Privacy: "local",
		ContentHash: core.HashObservation("t "+id, "discovery", content, "project"),
		Strength:    1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMergeProject(t *testing.T) {
	c, st := newTestCore(t)
	seedObs(t, st, "m1", "viejo", "uno")
	seedObs(t, st, "m2", "viejo", "dos")
	seedObs(t, st, "m3", "nuevo", "uno") // dup por contenido? hash incluye title → distinto; usar mismo título
	// m3 con mismo título/contenido que m1 para forzar dedup
	if err := st.ExecRaw("UPDATE observations SET title='t m1', content='uno', content_hash=? WHERE id='m3'", core.HashObservation("t m1", "discovery", "uno", "project")); err != nil {
		t.Fatal(err)
	}
	res, err := c.MergeProject("viejo", "nuevo")
	if err != nil {
		t.Fatal(err)
	}
	if res["moved"].(int) != 1 || res["duplicates_archived"].(int) != 1 {
		t.Fatalf("res=%v", res)
	}
	if o, _, _ := st.GetByID("m1"); o.ArchivedAt == nil {
		t.Fatal("m1 (duplicada de m3 en destino) debió archivarse")
	}
	if o, ok, _ := st.GetByID("m2"); !ok || o.Project != "nuevo" {
		t.Fatalf("m2 no movida: %+v", o)
	}
	if _, err := c.MergeProject("x", "x"); err == nil {
		t.Fatal("from==to debió fallar")
	}
}

func TestMemReplace(t *testing.T) {
	c, st := newTestCore(t)
	seedObs(t, st, "r1", "demo", "contenido viejo")
	res, err := c.MemReplace(core.MemReplaceInput{ID: "r1", Title: "t r1", Content: "contenido nuevo"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ID != "r1-r1" || res.Status != "replaced" {
		t.Fatalf("res=%+v", res)
	}
	old, _, _ := st.GetByID("r1")
	if old.SupersededBy == nil || *old.SupersededBy != "r1-r1" {
		t.Fatalf("vieja no marcada superseded: %+v", old)
	}
	nu, ok, _ := st.GetByID("r1-r1")
	if !ok || nu.Content != "contenido nuevo" || nu.Type != "discovery" || nu.RevisionCnt != 1 {
		t.Fatalf("nueva revisión mal: %+v", nu)
	}
	if _, err := c.MemReplace(core.MemReplaceInput{ID: "nope", Title: "x", Content: "y"}); err == nil {
		t.Fatal("replace de ID inexistente debió fallar")
	}
}
