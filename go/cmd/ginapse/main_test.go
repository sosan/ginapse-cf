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
		"":            "duckdb",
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
		"duckdb":      "duckdb",
		"ddb":         "duckdb",
		"duckdb-tei":  "duckdb-tei",
		"DDB-TEI":     "duckdb-tei",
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
	if got := backendName(); got != "duckdb" {
		t.Fatalf("backendName() = %q, want duckdb (default)", got)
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
	for _, migration := range []string{"postgres.sql"} {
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
		schedWait(rt.sched)
		_ = rt.core.Store().Delete(saved.ID, true)
		_ = rt.core.Vectors().Delete([]string{saved.ID})
	}()

	schedWait(rt.sched) // let the async embedding land before querying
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

// TestClickHouseTEIRuntimeEndToEnd — Fase 9 e2e: one ClickHouse serves the
// relational/FTS port and the four palace vector tables; TEI (real server)
// provides the 768-dim embeddings. Disposable stack:
// GINAPSE_TEST_CH_URL + GINAPSE_TEST_TEI_URL.
func TestClickHouseTEIRuntimeEndToEnd(t *testing.T) {
	chURL := os.Getenv("GINAPSE_TEST_CH_URL")
	teiURL := os.Getenv("GINAPSE_TEST_TEI_URL")
	if chURL == "" || teiURL == "" {
		t.Skip("set GINAPSE_TEST_CH_URL and GINAPSE_TEST_TEI_URL to run the clickhouse-tei e2e test")
	}

	t.Setenv("CLICKHOUSE_URL", chURL)
	t.Setenv("CLICKHOUSE_DB", getenvDefault("GINAPSE_TEST_CH_DB", "ginapse"))
	t.Setenv("CLICKHOUSE_USER", getenvDefault("GINAPSE_TEST_CH_USER", "default"))
	t.Setenv("CLICKHOUSE_PASSWORD", os.Getenv("GINAPSE_TEST_CH_PASSWORD"))
	t.Setenv("CLICKHOUSE_VECTOR_DIMS", "768")
	t.Setenv("TEI_URL", teiURL)
	t.Setenv("TEI_MODEL", getenvDefault("GINAPSE_TEST_TEI_MODEL", "BAAI/bge-base-en-v1.5"))
	t.Setenv("TEI_DIMS", "768")

	rt, err := buildRuntimeFor("clickhouse-tei")
	if err != nil {
		t.Fatal(err)
	}
	defer rt.close()
	if rt.sqlite != nil {
		t.Fatal("clickhouse runtime must not expose a SQLite store")
	}

	project := "e2e-clickhouse-tei"
	saved, err := rt.core.MemSave(core.MemSaveInput{
		Title:   "ClickHouse TEI wiring",
		Type:    core.ObsLearning,
		Content: "ClickHouse stores rows and vectors, TEI embeds them",
		Scope:   "project",
		Project: project,
		Privacy: core.PrivacyPublic,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		schedWait(rt.sched)
		_ = rt.core.Store().Delete(saved.ID, true)
		_ = rt.core.Vectors().Delete([]string{saved.ID})
	}()

	schedWait(rt.sched) // let the async TEI embedding land before querying
	if _, found, err := rt.core.Store().GetByID(saved.ID); err != nil || !found {
		t.Fatalf("GetByID found=%v, err=%v", found, err)
	}
	fts, err := rt.core.Store().Search("ClickHouse", core.SearchOpts{Project: new(project), Limit: 10})
	if err != nil || len(fts) == 0 || fts[0].Obs.ID != saved.ID {
		t.Fatalf("ClickHouse FTS search = %+v, err=%v", fts, err)
	}

	emb, err := rt.core.Embedder().Embed(&fts[0].Obs)
	if err != nil {
		t.Fatal(err)
	}
	if len(emb.Drawer) != 768 {
		t.Fatalf("TEI embedding dims = %d, want 768", len(emb.Drawer))
	}
	matches, err := rt.core.Vectors().Query(emb.Drawer, "drawer", 5, 0, false)
	if err != nil || len(matches) == 0 || matches[0].ID != saved.ID {
		t.Fatalf("ClickHouse vector query = %+v, err=%v", matches, err)
	}
	if matches[0].Score < 0.99 {
		t.Fatalf("identical vector scored %v, want ~1", matches[0].Score)
	}
	if _, err := rt.core.MemSearch(core.MemSearchInput{Query: "ClickHouse TEI", Project: new(project), Limit: 5}); err != nil {
		t.Fatalf("MemSearch: %v", err)
	}
}

func getenvDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// TestChdbSinAVX2ErrorClaro — chdb embebido en CPU sin AVX2 muere con SIGILL
// (no recuperable); buildRuntime debe fallar con error claro ANTES de cargar
// libchdb, nunca con SIGILL.
func TestChdbSinAVX2ErrorClaro(t *testing.T) {
	t.Setenv("GINAPSE_BACKEND", "chdb")
	old := cpuHasAVX2
	cpuHasAVX2 = func() bool { return false }
	defer func() { cpuHasAVX2 = old }()
	_, err := buildRuntime()
	if err == nil {
		t.Fatal("chdb sin AVX2 debe devolver error, no arrancar")
	}
	if !strings.Contains(err.Error(), "AVX2") {
		t.Fatalf("error debe nombrar AVX2: %v", err)
	}
}

// TestDefaultBackendDuckDBTEI — el default ya no es chdb (evita el SIGILL en
// CPUs sin AVX2): GINAPSE_BACKEND vacío → duckdb-tei.
func TestDefaultBackendDuckDB(t *testing.T) {
	t.Setenv("GINAPSE_BACKEND", "")
	if got := backendName(); got != "duckdb" {
		t.Fatalf("default backend = %q, want duckdb-tei", got)
	}
}
