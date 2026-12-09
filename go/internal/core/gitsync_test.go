package core_test

import (
	"os"
	"path/filepath"
	"testing"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

func TestNormalizeProjectName(t *testing.T) {
	cases := map[string]string{
		"My Repo!":    "my-repo",
		"ginapse_cf":  "ginapse-cf",
		"  Foo/Bar  ": "foo-bar",
		"already-ok":  "already-ok",
		"":            "",
	}
	for in, want := range cases {
		if got := core.NormalizeProjectName(in); got != want {
			t.Errorf("NormalizeProjectName(%q)=%q want %q", in, got, want)
		}
	}
}

func TestDetectProjectGitRemote(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[remote \"origin\"]\n\turl = git@github.com:Owner/MiProyecto.git\n"
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	// subdir dentro del repo también resuelve
	sub := filepath.Join(dir, "go", "internal")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GINAPSE_PROJECT", "")
	if got := core.DetectProject(sub); got != "miproyecto" {
		t.Fatalf("DetectProject(subdir)=%q want miproyecto", got)
	}
	// GINAPSE_PROJECT gana
	t.Setenv("GINAPSE_PROJECT", "Forzado")
	if got := core.DetectProject(sub); got != "forzado" {
		t.Fatalf("env override=%q want forzado", got)
	}
	// sin .git → basename del cwd
	t.Setenv("GINAPSE_PROJECT", "")
	bare := t.TempDir()
	if got := core.DetectProject(bare); got != core.NormalizeProjectName(filepath.Base(bare)) {
		t.Fatalf("fallback cwd=%q", got)
	}
}

func TestGitSyncExportImport(t *testing.T) {
	st, err := store.Open(t.TempDir()+"/test.db", store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{})
	now := int64(1700000000000)
	save := func(id, content, privacy string) {
		if _, err := st.Save(core.Observation{
			ID: id, Title: "t " + id, Type: "discovery", Content: content,
			Project: "demo", Scope: "project", Privacy: privacy,
			ContentHash: "h" + id, Strength: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("g1", "conv de auth", "local")
	save("g2", "secreto de sesión", "session") // nunca sale
	save("g3", "otro proyecto", "local")
	// g3 en otro proyecto
	if err := st.ExecRaw("UPDATE observations SET project='otro' WHERE id='g3'"); err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	res, err := c.ExportProject("demo", repo)
	if err != nil {
		t.Fatal(err)
	}
	if res["exported"].(int) != 1 { // solo g1 (g2 session, g3 otro proyecto)
		t.Fatalf("exported=%v", res["exported"])
	}

	// importar en otra "máquina" (otro store) → entra g1, dedup al reimportar
	st2, err := store.Open(t.TempDir()+"/test2.db", store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st2.Close() })
	c2 := core.NewGinapseCore(st2, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{})
	imp, err := c2.ImportProject(repo, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if imp["imported"].(int) != 1 {
		t.Fatalf("imported=%v", imp)
	}
	imp2, err := c2.ImportProject(repo, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if imp2["imported"].(int) != 0 || imp2["skipped"].(int) != 1 {
		t.Fatalf("reimport dedup: %v", imp2)
	}
	// g2 (session) no está en st2
	if _, ok, _ := st2.GetByID("g2"); ok {
		t.Fatal("privacy session se exportó/importó")
	}
}
