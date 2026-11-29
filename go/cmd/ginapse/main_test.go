package main

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	core "ginapse-go/internal/core"
)

func TestNormalizeBackend(t *testing.T) {
	cases := map[string]string{
		"":            "chdb",
		"chdb":        "chdb",
		"chdb-tei":    "chdb-tei",
		"local":       "local",
		"SQLite":      "local",
		" selfhosted": "selfhosted",
		"self-hosted": "selfhosted",
		"Postgres":    "selfhosted",
		"pg":          "selfhosted",
		"clickhouse":  "clickhouse",
		"ch":          "clickhouse",
		"ch-tei":      "clickhouse-tei",
		"weird":       "weird",
	}
	for raw, want := range cases {
		if got := normalizeBackend(raw); got != want {
			t.Errorf("normalizeBackend(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestBackendNameUsesEnv(t *testing.T) {
	t.Setenv("GINAPSE_BACKEND", "selfhosted")
	if got := backendName(); got != "selfhosted" {
		t.Fatalf("backendName() = %q", got)
	}
	t.Setenv("GINAPSE_BACKEND", "")
	if got := backendName(); got != "chdb" {
		t.Fatalf("backendName() = %q, want chdb (default)", got)
	}
}

func TestServeOptions(t *testing.T) {
	t.Setenv("PORT", "")
	backend, port, err := serveOptions(nil)
	if err != nil || backend != "" || port != 7437 {
		t.Fatalf("defaults = (%q, %d, %v)", backend, port, err)
	}

	t.Setenv("PORT", "8123")
	if _, port, err := serveOptions(nil); err != nil || port != 8123 {
		t.Fatalf("PORT env ignored: (%d, %v)", port, err)
	}

	backend, port, err = serveOptions([]string{"--backend", "selfhosted", "9000"})
	if err != nil || backend != "selfhosted" || port != 9000 {
		t.Fatalf("args = (%q, %d, %v)", backend, port, err)
	}
	backend, port, err = serveOptions([]string{"9001", "--backend=selfhosted"})
	if err != nil || backend != "selfhosted" || port != 9001 {
		t.Fatalf("--backend=value form = (%q, %d, %v)", backend, port, err)
	}
	if _, port, err := serveOptions([]string{"--port=9100"}); err != nil || port != 9100 {
		t.Fatalf("--port=value form = (%d, %v)", port, err)
	}
	if _, _, err := serveOptions([]string{"--backend="}); err == nil {
		t.Fatal("empty --backend accepted")
	}
	if _, _, err := serveOptions([]string{"--port", "0"}); err == nil {
		t.Fatal("port 0 accepted")
	}
	if _, _, err := serveOptions([]string{"nonsense"}); err == nil {
		t.Fatal("unknown option accepted")
	}
}

func TestBuildSelfHostedRuntimeRequiresDATABASEURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("GINAPSE_DATABASE_URL", "")
	if _, err := buildRuntimeFor("selfhosted"); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("error = %v, want DATABASE_URL requirement", err)
	}
}

// TestSelfHostedRuntimeEndToEnd exercises the full Fase 8 wiring: Postgres for
// the relational/FTS port, Qdrant for the four palace levels. Both services
// must be disposable: set GINAPSE_TEST_PG_URL and GINAPSE_TEST_QDRANT_URL.
// The PostgreSQL migrations are applied (idempotently) to the target database.
func TestSelfHostedRuntimeEndToEnd(t *testing.T) {
	pgURL := os.Getenv("GINAPSE_TEST_PG_URL")
	qdrantURL := os.Getenv("GINAPSE_TEST_QDRANT_URL")
	if pgURL == "" || qdrantURL == "" {
		t.Skip("set GINAPSE_TEST_PG_URL and GINAPSE_TEST_QDRANT_URL to run the selfhosted e2e test")
	}

	db, err := sql.Open("pgx", pgURL)
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range []string{
		"001_init_pg.sql", "002_v0.3_pg.sql",
		"005_v0.5_edge_provenance_pg.sql", "006_v0.6_session_keepalive_pg.sql",
	} {
		path := filepath.Join("..", "..", "..", "migrations", "other-engines", migration)
		contents, err := os.ReadFile(path)
		if err != nil {
			db.Close()
			t.Fatalf("read migration %s: %v", migration, err)
		}
		if _, err := db.Exec(string(contents)); err != nil {
			db.Close()
			t.Fatalf("apply migration %s: %v", migration, err)
		}
	}
	db.Close()

	for _, level := range []string{"root", "wing", "room", "drawer"} {
		req, err := http.NewRequest(http.MethodDelete, strings.TrimRight(qdrantURL, "/")+"/collections/ginapse_"+level, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("reset qdrant collection %s: %v", level, err)
		}
		resp.Body.Close()
	}

	t.Setenv("DATABASE_URL", pgURL)
	t.Setenv("QDRANT_URL", qdrantURL)
	t.Setenv("GINAPSE_EMBEDDER", "hash")
	t.Setenv("GINAPSE_QDRANT_DIMS", "")

	rt, err := buildRuntimeFor("selfhosted")
	if err != nil {
		t.Fatal(err)
	}
	defer rt.close()
	if rt.sqlite != nil {
		t.Fatal("selfhosted runtime must not expose a SQLite store (sync is local-only)")
	}

	project := "e2e-selfhosted"
	saved, err := rt.core.MemSave(core.MemSaveInput{
		Title:   "Self-hosted wiring",
		Type:    core.ObsLearning,
		Content: "Postgres and Qdrant answer together",
		Scope:   "project",
		Project: project,
		Privacy: core.PrivacyPublic,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		rt.sched.Wait()
		_ = rt.core.Store().Delete(saved.ID, true)
		_ = rt.core.Vectors().Delete([]string{saved.ID})
	}()

	rt.sched.Wait() // let the async embedding land before querying
	if _, found, err := rt.core.Store().GetByID(saved.ID); err != nil || !found {
		t.Fatalf("GetByID found=%v, err=%v", found, err)
	}
	fts, err := rt.core.Store().Search("Qdrant", core.SearchOpts{Project: new(project), Limit: 10})
	if err != nil || len(fts) == 0 || fts[0].Obs.ID != saved.ID {
		t.Fatalf("Postgres FTS search = %+v, err=%v", fts, err)
	}

	emb, err := rt.core.Embedder().Embed(&fts[0].Obs)
	if err != nil {
		t.Fatal(err)
	}
	matches, err := rt.core.Vectors().Query(emb.Drawer, "drawer", 5, 0, false)
	if err != nil || len(matches) == 0 || matches[0].ID != saved.ID {
		t.Fatalf("Qdrant query = %+v, err=%v", matches, err)
	}
	if matches[0].Score < 0.99 {
		t.Fatalf("identical vector scored %v, want ~1", matches[0].Score)
	}
	if _, err := rt.core.MemSearch(core.MemSearchInput{Query: "Postgres Qdrant", Project: new(project), Limit: 5}); err != nil {
		t.Fatalf("MemSearch: %v", err)
	}
}
