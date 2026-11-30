package store

// Live schema-review tests for PostgreSQL, ported from the manual probes run
// against PostgreSQL 16.15 during the external schema review (t1.sh / t2.sh /
// fts.sql). They apply the repository's consolidated schema
// (migrations/other-engines/postgres.sql) and assert the reviewed behavior:
// v0.10 CHECKs, ginapse FTS config, conditional search_vec rebuild, GIN
// indexes — plus characterizations of known limitations.
//
// Gate: GINAPSE_TEST_PG_URL must point at a disposable PostgreSQL (superuser,
// because the schema creates pg_trgm/unaccent):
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

// applyPGSchema applies the single consolidated, idempotent schema file.
func applyPGSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	applyPGMigration(t, db, "postgres.sql")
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

// postgres.sql applies clean on a fresh install and is idempotent (run twice).
func TestPGLiveFreshInstallAndIdempotent(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGSchema(t, db)
	applyPGSchema(t, db) // second run must not fail
	n := pgScalar(t, db, "SELECT count(*)::text FROM schema_migrations WHERE name='postgres.sql'")
	if n != "1" {
		t.Fatalf("schema_migrations rows for postgres.sql = %s, want 1", n)
	}
}

// Old installs (pre-v0.5 CHECKs) reject 'rationale'/'rationale_for' until the
// consolidated schema replaces the constraints; invalid values must stay
// rejected afterwards.
func TestPGLiveOldInstallCheckDriftFixed(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGSchema(t, db)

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

	// Drift documented: without the repair the DB rejects what the app allows.
	if err := pgExecErr(t, db, pgObsInsert, "r1", "rationale"); err == nil {
		t.Fatal("pre-repair: type='rationale' must be rejected by the old CHECK")
	}
	if _, err := db.Exec(`INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at) VALUES ('d1','t','decision','c','p','s','h',0,1,1),('d2','t','decision','c','p','s','h',0,1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := pgExecErr(t, db, `INSERT INTO relations(source_id,target_id,type,evidence,created_at) VALUES ('d1','d2','rationale_for','e',1)`); err == nil {
		t.Fatal("pre-repair: type='rationale_for' must be rejected by the old CHECK")
	}

	applyPGSchema(t, db) // re-apply must repair the CHECKs

	if err := pgExecErr(t, db, pgObsInsert, "r1", "rationale"); err != nil {
		t.Fatalf("post-repair: type='rationale' must be accepted: %v", err)
	}
	if err := pgExecErr(t, db, `INSERT INTO relations(source_id,target_id,type,evidence,created_at) VALUES ('d1','d2','rationale_for','e',1)`); err != nil {
		t.Fatalf("post-repair: type='rationale_for' must be accepted: %v", err)
	}
	// Invalid values still rejected by the new CHECKs.
	if err := pgExecErr(t, db, pgObsInsert, "x", "nope"); err == nil {
		t.Fatal("post-repair: type='nope' must still be rejected")
	}
	if err := pgExecErr(t, db, `INSERT INTO relations(source_id,target_id,type,evidence,created_at,provenance) VALUES ('d1','d2','related','e',1,'bogus')`); err == nil {
		t.Fatal("post-repair: provenance='bogus' must be rejected")
	}
}

// topic_key ” collides in the unique index (CH stores ” by default, so sync
// CH→PG must map ”→NULL); NULLs are fine. Adding `topic_key <> ”` to the
// index predicate breaks the app's ON CONFLICT clause.
func TestPGLiveTopicKeyEmptyVsNull(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGSchema(t, db)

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

// downgradeSearchVecToEnglish simulates a pre-v0.11 install: search_vec pinned
// to 'english' and mixing `type` into the vector.
func downgradeSearchVecToEnglish(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, stmt := range []string{
		`DROP INDEX IF EXISTS idx_obs_fts`,
		`ALTER TABLE observations DROP COLUMN IF EXISTS search_vec`,
		`ALTER TABLE observations ADD COLUMN search_vec tsvector GENERATED ALWAYS AS (
		   to_tsvector('english',
		     coalesce(title, '') || ' ' ||
		     coalesce(content, '') || ' ' ||
		     coalesce(verbatim, '') || ' ' ||
		     coalesce(topic_key, '') || ' ' ||
		     coalesce(type, '')
		   )) STORED`,
		`CREATE INDEX idx_obs_fts ON observations USING GIN (search_vec)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// FTS: a legacy install has search_vec pinned to 'english' and mixes `type`
// into the vector (Spanish queries match nothing; 'decision' matches every
// decision). Re-applying postgres.sql rebuilds it with the 'ginapse' config
// (english stemming + unaccent): matches with and without accents, weights
// title over content, drops the type token.
func TestPGLiveFTSConfig(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGSchema(t, db)
	downgradeSearchVecToEnglish(t, db)

	if _, err := db.Exec(`INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at)
		VALUES ('s1','Decisión de configuración','decision','Se cambió la configuración de las sesiones y los índices','p','s','h',0,1,1),
		       ('s2','Retry de la cola','bugfix','Los reintentos fallaban','p','s','h',0,1,1)`); err != nil {
		t.Fatal(err)
	}
	// Legacy characterization: english config does not stem Spanish.
	for _, q := range []string{"configuraciones", "configuracion", "indice"} {
		n := pgScalar(t, db, `SELECT count(*)::text FROM observations WHERE search_vec @@ plainto_tsquery('english', $1)`, q)
		if n != "0" {
			t.Fatalf("english config unexpectedly matched %q (characterization: want 0)", q)
		}
	}
	// Legacy: `type` is inside search_vec, so 'decision' matches via the token.
	n := pgScalar(t, db, `SELECT count(*)::text FROM observations WHERE search_vec @@ plainto_tsquery('english', 'decision')`)
	if n != "1" {
		t.Fatalf("legacy: type token should make 'decision' match s1, got %s", n)
	}

	applyPGSchema(t, db) // must rebuild search_vec with 'ginapse'

	// Rebuilt: unaccent+english matches with and without accents.
	for _, q := range []string{"configuración", "configuracion", "configuraciones", "indice", "índices"} {
		n := pgScalar(t, db, `SELECT count(*)::text FROM observations WHERE search_vec @@ websearch_to_tsquery('ginapse', $1)`, q)
		if n != "1" {
			t.Fatalf("ginapse config must match %q, got %s", q, n)
		}
	}
	// Rebuilt: type is no longer in the vector.
	n = pgScalar(t, db, `SELECT count(*)::text FROM observations WHERE search_vec @@ websearch_to_tsquery('ginapse', 'decision')`)
	if n != "0" {
		t.Fatalf("rebuilt: 'decision' must not match via the type token, got %s", n)
	}
	// Content hit ranks.
	rank := pgScalar(t, db, `SELECT id FROM observations WHERE search_vec @@ websearch_to_tsquery('ginapse', 'cola') ORDER BY ts_rank(search_vec, websearch_to_tsquery('ginapse', 'cola')) DESC LIMIT 1`)
	if rank != "s2" {
		t.Fatalf("rank query: want s2, got %s", rank)
	}
	// Title weight A beats content weight B for the same term.
	if _, err := db.Exec(`INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at)
		VALUES ('s3','Cola en el título','pattern','nada relevante aquí','p','s','h',0,1,1)`); err != nil {
		t.Fatal(err)
	}
	top := pgScalar(t, db, `SELECT id FROM observations WHERE search_vec @@ websearch_to_tsquery('ginapse', 'cola') ORDER BY ts_rank(search_vec, websearch_to_tsquery('ginapse', 'cola')) DESC LIMIT 1`)
	if top != "s3" {
		t.Fatalf("title (weight A) must outrank content (weight B): want s3, got %s", top)
	}
}

// The GIN index on beliefs.evidence_ids must be used for containment lookups.
func TestPGLiveBeliefsGINIndexUsed(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGSchema(t, db)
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

// The (project, started_at DESC) index must serve per-project timelines.
func TestPGLiveSessionsProjectTimeIndexUsed(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGSchema(t, db)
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

// The consolidated schema contains NO provenance backfill UPDATE (the old
// 005 re-run overwrote manual edits and corrupted app-written extractor NULL
// rows). Re-applying postgres.sql must leave relations byte-identical.
func TestPGLiveRerunDoesNotOverwriteManualEdits(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGSchema(t, db)
	if _, err := db.Exec(`INSERT INTO observations(id,title,type,content,project,session_id,content_hash,last_accessed,created_at,updated_at) VALUES ('d1','t','decision','c','p','s','h',0,1,1),('d2','t','decision','c','p','s','h',0,1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO relations(source_id,target_id,type,evidence,created_at,provenance,confidence,extractor) VALUES ('d1','d2','extends','auto:sim',1,'USER',1.0,'manual-review')`); err != nil {
		t.Fatal(err)
	}
	before := pgScalar(t, db, `SELECT provenance||'|'||extractor FROM relations WHERE type='extends'`)
	if before != "USER|manual-review" {
		t.Fatalf("setup: before = %s", before)
	}
	applyPGSchema(t, db) // re-run
	after := pgScalar(t, db, `SELECT provenance||'|'||extractor FROM relations WHERE type='extends'`)
	if after != before {
		t.Fatalf("re-run must not overwrite manual edits (before=%s after=%s)", before, after)
	}

	// An AMBIGUOUS row with extractor NULL (the app writes NULL on purpose)
	// must survive re-runs untouched.
	if _, err := db.Exec(`INSERT INTO relations(source_id,target_id,type,evidence,created_at,provenance,confidence,extractor) VALUES ('d1','d2','related','llm-judge: parecen relacionadas',1,'AMBIGUOUS',0.42,NULL)`); err != nil {
		t.Fatal(err)
	}
	applyPGSchema(t, db)
	applyPGSchema(t, db) // re-run: idempotent
	got := pgScalar(t, db, `SELECT provenance||'|'||confidence::text||'|'||coalesce(extractor,'<NULL>') FROM relations WHERE type='related'`)
	if got != "AMBIGUOUS|0.42|<NULL>" {
		t.Fatalf("re-run must not touch relations (app writes extractor NULL on purpose), got %s", got)
	}
}

// search_vec is rebuilt only when it does not already use 'ginapse': the
// table filenode must change on the repair run and stay put on re-runs.
func TestPGLiveSearchVecRebuildConditional(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGSchema(t, db)
	f0 := pgScalar(t, db, `SELECT pg_relation_filenode('observations')::text`)
	downgradeSearchVecToEnglish(t, db)
	f1 := pgScalar(t, db, `SELECT pg_relation_filenode('observations')::text`)
	if f0 == f1 {
		t.Fatalf("downgrade must rewrite the table (filenode %s -> %s)", f0, f1)
	}
	applyPGSchema(t, db) // repair: must rebuild
	f2 := pgScalar(t, db, `SELECT pg_relation_filenode('observations')::text`)
	if f1 == f2 {
		t.Fatalf("repair run must rebuild search_vec (filenode %s -> %s)", f1, f2)
	}
	applyPGSchema(t, db) // re-run: no rebuild
	f3 := pgScalar(t, db, `SELECT pg_relation_filenode('observations')::text`)
	if f2 != f3 {
		t.Fatalf("re-run must NOT rewrite the table (filenode %s -> %s)", f2, f3)
	}
}

// The created_at index on search_log serves the retention purge (previously a
// seq scan with only (project, created_at)).
func TestPGLiveSearchLogCreatedIndex(t *testing.T) {
	db := pgLiveSchema(t)
	applyPGSchema(t, db)
	n := pgScalar(t, db, `SELECT count(*)::text FROM pg_indexes WHERE tablename='search_log' AND indexname='idx_search_log_created'`)
	if n != "1" {
		t.Fatalf("idx_search_log_created missing")
	}
}
