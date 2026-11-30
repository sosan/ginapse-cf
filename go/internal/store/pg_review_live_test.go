package store

// Live schema-review tests for PostgreSQL, ported from the manual probes run
// against PostgreSQL 16.15 during the external schema review (t1.sh / t2.sh /
// fts.sql). They apply the repository's real migrations and assert the fixed
// behavior from 007_v0.10_pg.sql plus characterizations of known limitations.
//
// Gate: GINAPSE_TEST_PG_URL must point at a disposable PostgreSQL (superuser,
// because 001 creates pg_trgm/unaccent):
//
//	GINAPSE_TEST_PG_URL="postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable" \
//	  go test ./internal/store -run 'TestPGLive' -v
//
// Each test uses its own schema and drops it on cleanup. Skipped in CI.

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pgLiveSchema(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("GINAPSE_TEST_PG_URL")
	if dsn == "" {
		t.Skip("set GINAPSE_TEST_PG_URL to run PostgreSQL live schema tests")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	schema := fmt.Sprintf("ginapse_live_%d", time.Now().UnixNano())
	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec("SET search_path TO " + schema + ", public"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("SET search_path TO public")
		_, _ = db.Exec("DROP SCHEMA " + schema + " CASCADE")
		_ = db.Close()
	})
	return db
}

func applyPGMigration(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "migrations", "other-engines", name)
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	if _, err := db.Exec(string(contents)); err != nil {
		t.Fatalf("apply migration %s: %v", name, err)
	}
}

func pgMigrationsAll(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, m := range []string{
		"001_init_pg.sql", "002_v0.3_pg.sql",
		"005_v0.5_edge_provenance_pg.sql", "006_v0.6_session_keepalive_pg.sql",
		"007_v0.10_pg.sql",
	} {
		applyPGMigration(t, db, m)
	}
}

func pgScalar(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	var s string
	if err := db.QueryRow(query, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

func pgExecErr(t *testing.T, db *sql.DB, query string, args ...any) error {
	t.Helper()
	_, err := db.Exec(query, args...)
	return err
}

const pgObsInsert = `INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at) VALUES ($1,'t',$2,'c','p','s','h',0,1,1)`

// 007 applies clean on a fresh install and is idempotent (run twice).
func TestPGLiveFreshInstallAndIdempotent007(t *testing.T) {
	db := pgLiveSchema(t)
	pgMigrationsAll(t, db)
	applyPGMigration(t, db, "007_v0.10_pg.sql") // second run must not fail
	n := pgScalar(t, db, "SELECT count(*)::text FROM schema_migrations WHERE name='007_v0.10_pg.sql'")
	if n != "1" {
		t.Fatalf("schema_migrations rows for 007 = %s, want 1", n)
	}
}

// Old installs (pre-v0.5 CHECKs) reject 'rationale'/'rationale_for' until 007
// replaces the constraints; invalid values must stay rejected afterwards.
func TestPGLiveOldInstallCheckDriftFixedBy007(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGMigration(t, db, "001_init_pg.sql")

	// Simulate a pre-v0.5 install: old CHECK sets, no provenance CHECK.
	for _, stmt := range []string{
		`ALTER TABLE observations DROP CONSTRAINT observations_type_check`,
		`ALTER TABLE observations ADD CONSTRAINT observations_type_check CHECK (type IN ('bugfix','architecture','decision','pattern','config','discovery','learning'))`,
		`ALTER TABLE relations DROP CONSTRAINT relations_type_check`,
		`ALTER TABLE relations ADD CONSTRAINT relations_type_check CHECK (type IN ('supersedes','contradicts','extends','related','caused_by'))`,
		`ALTER TABLE relations DROP CONSTRAINT relations_provenance_check`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []string{"002_v0.3_pg.sql", "005_v0.5_edge_provenance_pg.sql", "006_v0.6_session_keepalive_pg.sql"} {
		applyPGMigration(t, db, m)
	}

	// Drift documented: without 007 the DB rejects what the app allows.
	if err := pgExecErr(t, db, pgObsInsert, "r1", "rationale"); err == nil {
		t.Fatal("pre-007: type='rationale' must be rejected by the old CHECK")
	}
	if _, err := db.Exec(`INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at) VALUES ('d1','t','decision','c','p','s','h',0,1,1),('d2','t','decision','c','p','s','h',0,1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := pgExecErr(t, db, `INSERT INTO relations(source_id,target_id,type,evidence,created_at) VALUES ('d1','d2','rationale_for','e',1)`); err == nil {
		t.Fatal("pre-007: type='rationale_for' must be rejected by the old CHECK")
	}

	applyPGMigration(t, db, "007_v0.10_pg.sql")

	if err := pgExecErr(t, db, pgObsInsert, "r1", "rationale"); err != nil {
		t.Fatalf("post-007: type='rationale' must be accepted: %v", err)
	}
	if err := pgExecErr(t, db, `INSERT INTO relations(source_id,target_id,type,evidence,created_at) VALUES ('d1','d2','rationale_for','e',1)`); err != nil {
		t.Fatalf("post-007: type='rationale_for' must be accepted: %v", err)
	}
	// Invalid values still rejected by the new CHECKs.
	if err := pgExecErr(t, db, pgObsInsert, "x", "nope"); err == nil {
		t.Fatal("post-007: type='nope' must still be rejected")
	}
	if err := pgExecErr(t, db, `INSERT INTO relations(source_id,target_id,type,evidence,created_at,provenance) VALUES ('d1','d2','related','e',1,'bogus')`); err == nil {
		t.Fatal("post-007: provenance='bogus' must be rejected")
	}
}

// topic_key ” collides in the unique index (CH stores ” by default, so sync
// CH→PG must map ”→NULL); NULLs are fine. Adding `topic_key <> ”` to the
// index predicate breaks the app's ON CONFLICT clause.
func TestPGLiveTopicKeyEmptyVsNull(t *testing.T) {
	db := pgLiveSchema(t)
	pgMigrationsAll(t, db)

	obs := `INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at,topic_key) VALUES ($1,'t','decision','c','p','s','h',0,1,1,$2)`
	if err := pgExecErr(t, db, obs, "a", ""); err != nil {
		t.Fatalf("first '' insert: %v", err)
	}
	if err := pgExecErr(t, db, obs, "b", ""); err == nil || !strings.Contains(err.Error(), "idx_topic_key") {
		t.Fatalf("second '' must fail on idx_topic_key, got: %v", err)
	}
	// NULLs never collide (NULL <> NULL in unique indexes).
	nullObs := `INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at) VALUES ($1,'t','decision','c','p','s','h',0,1,1)`
	if err := pgExecErr(t, db, nullObs, "c"); err != nil {
		t.Fatal(err)
	}
	if err := pgExecErr(t, db, nullObs, "d"); err != nil {
		t.Fatal(err)
	}

	// Index variant with an extra `<> ''` predicate: the app's ON CONFLICT
	// predicate no longer matches any unique index.
	if _, err := db.Exec(`DROP INDEX idx_topic_key`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX idx_topic_key ON observations(topic_key, project, scope) WHERE topic_key IS NOT NULL AND topic_key <> '' AND deleted_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	err := pgExecErr(t, db, obs+` ON CONFLICT (topic_key, project, scope) WHERE topic_key IS NOT NULL AND deleted_at IS NULL DO UPDATE SET title='x'`, "e", "k1")
	if err == nil || !strings.Contains(err.Error(), "no unique or exclusion constraint") {
		t.Fatalf("ON CONFLICT must fail against the <>'' index, got: %v", err)
	}
}

// FTS characterization: search_vec is pinned to 'english', so Spanish queries
// without stemming match nothing; the unaccent+simple 'ginapse' config matches
// with and without accents; and `type` is mixed into the vector, so searching
// 'decision' matches every decision row.
func TestPGLiveFTSConfig(t *testing.T) {
	db := pgLiveSchema(t)
	pgMigrationsAll(t, db)

	if _, err := db.Exec(`INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at)
		VALUES ('s1','Decisión de configuración','decision','Se cambió la configuración de las sesiones y los índices','p','s','h',0,1,1)`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"configuraciones", "configuracion", "indice"} {
		n := pgScalar(t, db, `SELECT count(*)::text FROM observations WHERE search_vec @@ plainto_tsquery('english', $1)`, q)
		if n != "0" {
			t.Fatalf("english config unexpectedly matched %q (characterization: want 0)", q)
		}
	}

	// Proposed config (NOT applied to the schema): unaccent over simple.
	for _, stmt := range []string{
		`CREATE TEXT SEARCH CONFIGURATION ginapse (COPY = simple)`,
		`ALTER TEXT SEARCH CONFIGURATION ginapse ALTER MAPPING FOR hword, hword_part, word WITH unaccent, simple`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{"configuración", "configuracion", "Decision"} {
		n := pgScalar(t, db, `SELECT count(*)::text FROM observations WHERE to_tsvector('ginapse', title||' '||content) @@ plainto_tsquery('ginapse', $1)`, q)
		if n != "1" {
			t.Fatalf("ginapse config must match %q, got %s", q, n)
		}
	}

	// `type` is part of search_vec: 'decision' matches via the type token.
	vec := pgScalar(t, db, "SELECT search_vec::text FROM observations WHERE id='s1'")
	if !strings.Contains(vec, "'decision'") && !strings.Contains(vec, "decision") {
		t.Fatalf("search_vec should contain the type token: %s", vec)
	}
}

// 007's GIN index on beliefs.evidence_ids must be used for containment lookups.
func TestPGLiveBeliefsGINIndexUsed(t *testing.T) {
	db := pgLiveSchema(t)
	pgMigrationsAll(t, db)
	if _, err := db.Exec(`INSERT INTO beliefs(id,project,statement,evidence_ids,created_at,updated_at)
		SELECT 'b'||i,'p','s',jsonb_build_array('obs-'||i),1,1 FROM generate_series(1,20000) i`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ANALYZE beliefs"); err != nil {
		t.Fatal(err)
	}
	plan := pgScalar(t, db, `EXPLAIN SELECT id FROM beliefs WHERE evidence_ids @> '"obs-777"'::jsonb`)
	if !strings.Contains(plan, "idx_beliefs_evidence") {
		t.Fatalf("plan must use idx_beliefs_evidence:\n%s", plan)
	}
}

// 007's (project, started_at DESC) index must serve per-project timelines.
func TestPGLiveSessionsProjectTimeIndexUsed(t *testing.T) {
	db := pgLiveSchema(t)
	pgMigrationsAll(t, db)
	if _, err := db.Exec(`INSERT INTO sessions(id,project,started_at) SELECT 's'||i,'p'||(i%3),i FROM generate_series(1,20000) i`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ANALYZE sessions"); err != nil {
		t.Fatal(err)
	}
	plan := pgScalar(t, db, `EXPLAIN SELECT id FROM sessions WHERE project='p1' ORDER BY started_at DESC LIMIT 10`)
	if !strings.Contains(plan, "idx_sessions_project_time") {
		t.Fatalf("plan must use idx_sessions_project_time:\n%s", plan)
	}
}

// Characterization of a known hazard: re-running 005 overwrites later manual
// edits of a relation (provenance/confidence/extractor). Pinned here so the
// behavior is visible; the fix (`WHERE extractor IS NULL` in 005's UPDATE)
// is deliberately not applied to the already-published migration.
func TestPGLive005RerunOverwritesManualEdits(t *testing.T) {
	db := pgLiveSchema(t)
	for _, m := range []string{"001_init_pg.sql", "002_v0.3_pg.sql"} {
		applyPGMigration(t, db, m)
	}
	if _, err := db.Exec(`INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at) VALUES ('d1','t','decision','c','p','s','h',0,1,1),('d2','t','decision','c','p','s','h',0,1,1)`); err != nil {
		t.Fatal(err)
	}
	applyPGMigration(t, db, "005_v0.5_edge_provenance_pg.sql")
	if _, err := db.Exec(`INSERT INTO relations(source_id,target_id,type,evidence,created_at,provenance,confidence,extractor) VALUES ('d1','d2','extends','auto:sim',1,'USER',1.0,'manual-review')`); err != nil {
		t.Fatal(err)
	}
	before := pgScalar(t, db, `SELECT provenance||'|'||extractor FROM relations WHERE type='extends'`)
	if before != "USER|manual-review" {
		t.Fatalf("setup: before = %s", before)
	}
	applyPGMigration(t, db, "005_v0.5_edge_provenance_pg.sql") // re-run
	after := pgScalar(t, db, `SELECT provenance||'|'||extractor FROM relations WHERE type='extends'`)
	if after == before {
		t.Fatalf("characterization changed: re-running 005 no longer overwrites (before=%s after=%s) — apply the WHERE extractor IS NULL fix", before, after)
	}
	t.Logf("re-running 005 overwrote manual edit: %s -> %s (known hazard)", before, after)
}
