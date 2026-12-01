package chdb

// Behavioral tests against the REAL embedded engine (chDB). They mirror the
// chDB Python probes used during the schema review (upsert semantics, JSONEachRow
// typing, CHECK batch aborts, weak_observations predicate, TTL partitions,
// stale vector versions, dims mismatch, projection+FINAL interaction).
//
// Skipped unless GINAPSE_CHDB_LIVE=1 — the engine needs AVX2+ and is never
// opened in CI (older CPUs die with SIGILL).

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	chdbdriver "github.com/chdb-io/chdb-go/v2/chdb/driver"

	"ginapse-go/internal/clickhouse"
	"ginapse-go/internal/core"
)

func liveStore(t *testing.T, dims int) (*clickhouse.Store, *Querier) {
	t.Helper()
	if os.Getenv("GINAPSE_CHDB_LIVE") != "1" {
		t.Skip("set GINAPSE_CHDB_LIVE=1 to run against the real embedded engine (needs AVX2+)")
	}
	if testing.Short() {
		t.Skip("live engine tests need -short=false")
	}
	dsn := "session=" + filepath.Join(t.TempDir(), "db")
	pre, err := sql.Open("chdb", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pre.Exec("CREATE DATABASE IF NOT EXISTS ginapse"); err != nil {
		t.Fatal(err)
	}
	pre.Close()
	inner, err := chdbdriver.Driver{}.OpenConnector(dsn)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(&useConnector{inner: inner, database: "ginapse"})
	t.Cleanup(func() { db.Close() })
	q := &Querier{db: db}
	st, err := clickhouse.NewWithQuerier(clickhouse.Config{Database: "ginapse", VectorDims: dims}, q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, q
}

func liveQ(t *testing.T, q *Querier, sqlStr string, params map[string]string) []map[string]any {
	t.Helper()
	rows, err := q.SelectMaps(context.Background(), "ginapse", sqlStr, params)
	if err != nil {
		t.Fatalf("%s: %v", sqlStr, err)
	}
	return rows
}

func liveExec(t *testing.T, q *Querier, sqlStr string) {
	t.Helper()
	if err := q.Exec(context.Background(), "ginapse", sqlStr, nil); err != nil {
		t.Fatalf("%s: %v", sqlStr, err)
	}
}

func liveInsert(t *testing.T, q *Querier, table string, rows ...string) error {
	t.Helper()
	return q.ExecData(context.Background(), "ginapse",
		"INSERT INTO "+table+" FORMAT JSONEachRow", strings.Join(rows, "\n"))
}

// 1. Upsert by (project, id) + lost update: a stale full-row reinsert (reader
// bumping access_count) with a higher updated_at overwrites a newer edit.
// Characterization of ReplacingMergeTree semantics — the reason the app does
// find-then-update and never blind reinserts.
func TestLiveUpsertAndLostUpdate(t *testing.T) {
	_, q := liveStore(t, 4)
	base := `{"id":"o1","title":"t","type":"decision","content":"V1","project":"p","session_id":"s1","content_hash":"h1","created_at":1000,"updated_at":1000}`
	if err := liveInsert(t, q, "observations", base); err != nil {
		t.Fatal(err)
	}
	edit := `{"id":"o1","title":"t","type":"decision","content":"V2 edit","project":"p","session_id":"s1","content_hash":"h1","created_at":1000,"updated_at":2000}`
	stale := `{"id":"o1","title":"t","type":"decision","content":"V1","project":"p","session_id":"s1","content_hash":"h1","created_at":1000,"updated_at":3000,"access_count":1}`
	if err := liveInsert(t, q, "observations", edit, stale); err != nil {
		t.Fatal(err)
	}
	rows := liveQ(t, q, "SELECT content, access_count FROM observations FINAL WHERE id = {id:String}", map[string]string{"id": "o1"})
	if len(rows) != 1 {
		t.Fatalf("rows = %#v", rows)
	}
	if rows[0]["content"] != "V1" || toInt64(rows[0]["access_count"]) != 1 {
		t.Fatalf("lost update NOT reproduced (want V1/1): %#v", rows[0])
	}
	// Same id, different project = different row (ORDER BY project, id).
	other := strings.Replace(base, `"project":"p"`, `"project":"q"`, 1)
	if err := liveInsert(t, q, "observations", other); err != nil {
		t.Fatal(err)
	}
	n := liveQ(t, q, "SELECT count() AS n FROM observations FINAL WHERE id = {id:String}", map[string]string{"id": "o1"})
	if toInt64(n[0]["n"]) != 2 {
		t.Fatalf("want 2 rows across projects, got %#v", n[0])
	}
}

// 2. JSONEachRow typing: bool → UInt8; Array(String) takes a real array, a
// JSON-encoded string is rejected (unlike PG JSONB).
func TestLiveJSONEachRowTyping(t *testing.T) {
	_, q := liveStore(t, 4)
	row := `{"id":"o2","title":"t","type":"decision","content":"c","project":"p","session_id":"s","content_hash":"h","created_at":1,"updated_at":1,"pinned":true}`
	if err := liveInsert(t, q, "observations", row); err != nil {
		t.Fatal(err)
	}
	rows := liveQ(t, q, "SELECT pinned FROM observations FINAL WHERE id = 'o2'", nil)
	if toInt64(rows[0]["pinned"]) != 1 {
		t.Fatalf("bool true must land as UInt8 1: %#v", rows[0])
	}
	if err := liveInsert(t, q, "search_log",
		`{"id":"a","query":"x","project":"p","result_types":["bugfix","decision"],"result_count":2,"created_at":1700000000000}`); err != nil {
		t.Fatalf("real array must insert: %v", err)
	}
	err := liveInsert(t, q, "search_log",
		`{"id":"b","query":"x","project":"p","result_types":"[\"bugfix\"]","result_count":1,"created_at":1700000000000}`)
	if err == nil {
		t.Fatal("JSON string for Array(String) must be rejected")
	}
	got := liveQ(t, q, "SELECT result_types FROM search_log WHERE id = 'a'", nil)
	types, ok := got[0]["result_types"].([]any)
	if !ok || len(types) != 2 {
		t.Fatalf("array column = %#v", got[0]["result_types"])
	}
}

// 3. A CHECK violation aborts the whole INSERT batch (validate in app before
// insert, e.g. for imports/sync).
func TestLiveCheckAbortsWholeBatch(t *testing.T) {
	_, q := liveStore(t, 4)
	good := `{"id":"o4","title":"t","type":"decision","content":"c","project":"p","session_id":"s","content_hash":"h","created_at":1,"updated_at":1}`
	bad := `{"id":"o3","title":"t","type":"nuevo_tipo","content":"c","project":"p","session_id":"s","content_hash":"h","created_at":1,"updated_at":1}`
	if err := liveInsert(t, q, "observations", good, bad); err == nil {
		t.Fatal("CHECK violation must fail the insert")
	}
	rows := liveQ(t, q, "SELECT count() AS n FROM observations WHERE id IN ('o3','o4')", nil)
	if toInt64(rows[0]["n"]) != 0 {
		t.Fatalf("whole batch must be rolled back: %#v", rows[0])
	}
}

// 4. weak_observations predicate == PG archivable_observations (v0.3): pinned
// or high-saliency rows are never decay candidates.
func TestLiveWeakObservationsPredicate(t *testing.T) {
	_, q := liveStore(t, 4)
	base := `"title":"t","type":"decision","content":"c","project":"p","session_id":"s","content_hash":"h","created_at":1,"updated_at":1`
	pinned := `{"id":"o5","strength":0.1,"saliency":0.9,"pinned":1,` + base + `}`
	weak := `{"id":"o6","strength":0.1,"saliency":0.1,"pinned":0,` + base + `}`
	superseded := `{"id":"o7","strength":0.1,"saliency":0.1,"pinned":0,"superseded_by":"b1",` + base + `}`
	if err := liveInsert(t, q, "observations", pinned, weak, superseded); err != nil {
		t.Fatal(err)
	}
	rows := liveQ(t, q, "SELECT id FROM weak_observations WHERE id IN ('o5','o6','o7')", nil)
	if len(rows) != 1 || rows[0]["id"] != "o6" {
		t.Fatalf("only the plain weak row may appear: %#v", rows)
	}
}

// 5. search_log retention: monthly partitions + TTL 3 months
// (ttl_only_drop_parts=1); a row lands in its created_at month partition.
func TestLiveSearchLogTTL(t *testing.T) {
	_, q := liveStore(t, 4)
	def := liveQ(t, q, "SHOW CREATE TABLE search_log", nil)
	ddl, _ := def[0]["statement"].(string)
	if !strings.Contains(ddl, "PARTITION BY toYYYYMM") || !strings.Contains(ddl, "TTL") || !strings.Contains(ddl, "ttl_only_drop_parts") {
		t.Fatalf("search_log DDL missing partition/TTL: %s", ddl)
	}
	if err := liveInsert(t, q, "search_log",
		`{"id":"old","query":"x","project":"p","result_types":[],"result_count":0,"created_at":1700000000000}`); err != nil {
		t.Fatal(err)
	}
	parts := liveQ(t, q, "SELECT DISTINCT partition FROM system.parts WHERE table = 'search_log' AND active", nil)
	found := false
	for _, p := range parts {
		if fmt.Sprint(p["partition"]) == "202311" {
			found = true
		}
	}
	if !found {
		t.Fatalf("want partition 202311: %#v", parts)
	}
}

// 6. Stale vector versions: without FINAL a pre-merge row is visible and wins
// with distance 0; the adapter's argMax(score, updated_at) must pick the
// newest version instead.
func TestLiveStaleVectorVersion(t *testing.T) {
	st, q := liveStore(t, 4)
	v1 := []float64{1, 0, 0, 0}
	v2 := []float64{0, 1, 0, 0}
	if err := st.Vectors().Insert("o5", core.EmbeddingMap{Drawer: v1}); err != nil {
		t.Fatal(err)
	}
	if err := st.Vectors().Insert("o5", core.EmbeddingMap{Drawer: v2}); err != nil {
		t.Fatal(err)
	}
	// Raw: both rows may still be visible pre-merge (lightweight DELETE is async).
	raw := liveQ(t, q, "SELECT count() AS n FROM vectors_drawer WHERE obs_id = 'o5'", nil)
	t.Logf("rows for o5 without FINAL (pre-merge): %v", raw[0]["n"])
	// Adapter query must return o5 with score ~1 against v2 (its newest vector).
	matches, err := st.Vectors().Query(v2, "drawer", 5, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) == 0 || matches[0].ID != "o5" || matches[0].Score < 0.999 {
		t.Fatalf("argMax must pick the newest version (score~1): %#v", matches)
	}
}

// 7. Mixed dims in one table (no ANN index): cosineDistance over all rows
// errors; filtering by model keeps it working. The adapter always sends
// dims-matching vectors (checked at insert), so this documents the constraint.
func TestLiveMixedDims(t *testing.T) {
	_, q := liveStore(t, 4)
	liveExec(t, q, "DROP TABLE IF EXISTS vnoidx")
	liveExec(t, q, "CREATE TABLE vnoidx (obs_id String, model String, vector Array(Float32)) ENGINE=MergeTree ORDER BY obs_id")
	if err := liveInsert(t, q, "vnoidx",
		`{"obs_id":"a","model":"m1","vector":[0.1,0.2,0.3,0.4]}`,
		`{"obs_id":"b","model":"m2","vector":[0.1,0.2]}`); err != nil {
		t.Fatal(err)
	}
	err := q.Exec(context.Background(), "ginapse",
		"SELECT obs_id, cosineDistance(vector, [0.1,0.2,0.3,0.4]::Array(Float32)) FROM vnoidx", nil)
	if err == nil {
		t.Fatal("mixed dims without model filter must error (SIZES_OF_ARRAYS_DONT_MATCH)")
	}
	rows := liveQ(t, q, "SELECT obs_id FROM vnoidx WHERE model = 'm1' ORDER BY cosineDistance(vector, [0.1,0.2,0.3,0.4]::Array(Float32)) LIMIT 1", nil)
	if len(rows) != 1 || rows[0]["obs_id"] != "a" {
		t.Fatalf("model-filtered query: %#v", rows)
	}
}

// 8. Projection on ReplacingMergeTree: needs deduplicate_merge_projection_mode
// = 'rebuild' BEFORE ADD PROJECTION, and queries with FINAL reject the
// projection (error 584) — so time-range reads keep using the minmax index
// when FINAL is required.
func TestLiveProjectionFinalInteraction(t *testing.T) {
	_, q := liveStore(t, 4)
	ctx := context.Background()
	if err := q.Exec(ctx, "ginapse", "ALTER TABLE observations ADD PROJECTION by_time (SELECT * ORDER BY project, created_at)", nil); err == nil {
		t.Fatal("ADD PROJECTION without rebuild mode must fail (code 344)")
	}
	liveExec(t, q, "ALTER TABLE observations MODIFY SETTING deduplicate_merge_projection_mode='rebuild'")
	liveExec(t, q, "ALTER TABLE observations ADD PROJECTION by_time (SELECT * ORDER BY project, created_at)")
	liveExec(t, q, "ALTER TABLE observations MATERIALIZE PROJECTION by_time SETTINGS mutations_sync=2")
	plan := liveQ(t, q, "EXPLAIN SELECT id FROM observations WHERE project='p' AND created_at > 0 ORDER BY created_at DESC LIMIT 20", nil)
	joined := fmt.Sprint(plan)
	if !strings.Contains(joined, "by_time") {
		t.Fatalf("projection not used without FINAL: %s", joined)
	}
	err := q.Exec(ctx, "ginapse",
		"SELECT id FROM observations FINAL WHERE project='p' AND created_at > 0 LIMIT 1 SETTINGS force_optimize_projection=1", nil)
	if err == nil || !strings.Contains(err.Error(), "584") {
		t.Fatalf("FINAL + force_optimize_projection must fail with 584, got: %v", err)
	}
}

// Write rule (clickhouse.sql header): UpdateDecay is a state write — it must keep
// the read updated_at so a stale access write cannot overwrite a newer edit
// (lost update verified on chDB 26.11 when updated_at was bumped).
func TestLiveUpdateDecayPreservesVersion(t *testing.T) {
	st, q := liveStore(t, 4)
	now := int64(1700000000000)
	obs := core.Observation{
		ID: "decay-1", Title: "t", Type: core.ObsDecision, Content: "V2 edit",
		Project: "p", SessionID: "s", ContentHash: "h", Strength: 0.9,
		LastAccessed: now, CreatedAt: now, UpdatedAt: 2000,
	}
	if _, err := st.Save(obs); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateDecay("decay-1", 0.5, 1, now); err != nil {
		t.Fatal(err)
	}
	rows := liveQ(t, q, "SELECT content, access_count, strength, updated_at FROM observations FINAL WHERE id = 'decay-1'", nil)
	if len(rows) != 1 {
		t.Fatalf("rows = %#v", rows)
	}
	if rows[0]["content"] != "V2 edit" || toInt64(rows[0]["updated_at"]) != 2000 {
		t.Fatalf("state write must preserve content+version: %#v", rows[0])
	}
	if toInt64(rows[0]["access_count"]) != 1 || toFloat64(rows[0]["strength"]) != 0.5 {
		t.Fatalf("decay fields not applied: %#v", rows[0])
	}
}

// liveApplyFileErr applies a multi-statement .sql file (comments stripped,
// split on ';') — the same statements clickhouse-client --multiquery runs —
// stopping at the first error. SELECTs go through SelectMaps.
func liveApplyFileErr(q *Querier, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var lines []string
	for _, l := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "--") {
			lines = append(lines, l)
		}
	}
	for _, stmt := range strings.Split(strings.Join(lines, "\n"), ";") {
		if stmt = strings.TrimSpace(stmt); stmt == "" {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(stmt), "SELECT") {
			if _, err := q.SelectMaps(context.Background(), "ginapse", stmt, nil); err != nil {
				return err
			}
		} else if err := q.Exec(context.Background(), "ginapse", stmt, nil); err != nil {
			return err
		}
	}
	return nil
}

func liveApplyFile(t *testing.T, q *Querier, path string) {
	t.Helper()
	if err := liveApplyFileErr(q, path); err != nil {
		t.Fatalf("apply %s: %v", path, err)
	}
}

// The real migrations/other-engines/clickhouse.sql must apply clean on a fresh
// chDB database and be idempotent on re-run (guards included).
func TestLiveClickHouseSQLFileFreshAndRerun(t *testing.T) {
	_, q := liveStore(t, 4)
	path := filepath.Join("..", "..", "..", "migrations", "other-engines", "clickhouse.sql")
	liveApplyFile(t, q, path)
	liveApplyFile(t, q, path) // idempotent
	n := liveQ(t, q, "SELECT count() AS n FROM system.tables WHERE database = 'ginapse'", nil)
	if toInt64(n[0]["n"]) < 15 {
		t.Fatalf("tables+views = %v, want >= 15", n[0]["n"])
	}
	eng := liveQ(t, q, "SELECT engine FROM system.tables WHERE database='ginapse' AND name='weak_observations'", nil)
	if eng[0]["engine"] != "View" {
		t.Fatalf("weak_observations engine = %v, want View", eng[0]["engine"])
	}
	// CHECK repair: 'rationale' must be accepted even on a pre-repair table.
	if err := q.Exec(context.Background(), "ginapse",
		"INSERT INTO observations (id,title,type,content,project,session_id,content_hash,created_at,updated_at) VALUES ('chk1','t','rationale','c','p','s','h',1,1)", nil); err != nil {
		t.Fatalf("type='rationale' must be accepted after the file: %v", err)
	}
}

// Applying the file over a legacy-key embedding_queue must abort at guard 0c.
func TestLiveClickHouseSQLFileGuardLegacyQueue(t *testing.T) {
	_, q := liveStore(t, 4)
	liveExec(t, q, "CREATE TABLE embedding_queue (obs_id String, content_hash String, level LowCardinality(String), status LowCardinality(String) DEFAULT 'pending', attempts UInt32 DEFAULT 0, queued_at Int64 CODEC(DoubleDelta, ZSTD(1)), updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1))) ENGINE = ReplacingMergeTree(updated_at) ORDER BY (status, obs_id, level)")
	err := liveApplyFileErr(q, filepath.Join("..", "..", "..", "migrations", "other-engines", "clickhouse.sql"))
	if err == nil || !strings.Contains(err.Error(), "legacy key") {
		t.Fatalf("file must abort on legacy queue key, got: %v", err)
	}
}

// clickhouse_queue_migrate.sql (run ONCE with workers stopped) migrates a
// legacy embedding_queue by copy + EXCHANGE TABLES keeping the latest state
// per (obs_id, level) — pending work must survive (a DROP+CREATE lost 500
// pending rows, verified on chDB 26.11).
func TestLiveEmbeddingQueueMigrationPreservesPending(t *testing.T) {
	_, q := liveStore(t, 4)
	ctx := context.Background()
	liveExec(t, q, "CREATE TABLE embedding_queue (obs_id String, content_hash String, level LowCardinality(String), status LowCardinality(String) DEFAULT 'pending', attempts UInt32 DEFAULT 0, queued_at Int64 CODEC(DoubleDelta, ZSTD(1)), updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1))) ENGINE = ReplacingMergeTree(updated_at) ORDER BY (status, obs_id, level)")
	if err := q.ExecData(ctx, "ginapse", "INSERT INTO embedding_queue (obs_id, content_hash, level, status, queued_at, updated_at) FORMAT JSONEachRow",
		`{"obs_id":"o1","content_hash":"h","level":"drawer","status":"pending","queued_at":1,"updated_at":1}`+"\n"+
			`{"obs_id":"o1","content_hash":"h","level":"drawer","status":"done","queued_at":1,"updated_at":2}`); err != nil {
		t.Fatal(err)
	}
	// 500 pending rows with the old key.
	liveExec(t, q, "INSERT INTO embedding_queue (obs_id, content_hash, level, status, queued_at, updated_at) SELECT 'o'||toString(number), 'h', 'drawer', 'pending', 1, 1 FROM numbers(500)")
	before := liveQ(t, q, "SELECT count() AS n FROM embedding_queue WHERE status = 'pending'", nil)
	if toInt64(before[0]["n"]) != 501 {
		t.Fatalf("setup: pending = %v", before[0]["n"])
	}

	// The real one-time migration file from the repo.
	liveApplyFile(t, q, filepath.Join("..", "..", "..", "migrations", "other-engines", "clickhouse_queue_migrate.sql"))

	// New key: one row per (obs_id, level); pending rows preserved.
	pending := liveQ(t, q, "SELECT count() AS n FROM embedding_queue FINAL WHERE status = 'pending'", nil)
	if toInt64(pending[0]["n"]) != 500 {
		t.Fatalf("pending after migration = %v, want 500 (o1 collapsed to done)", pending[0]["n"])
	}
	total := liveQ(t, q, "SELECT count() AS n FROM embedding_queue FINAL", nil)
	if toInt64(total[0]["n"]) != 501 {
		t.Fatalf("rows after migration = %v, want 501", total[0]["n"])
	}
	ddl := liveQ(t, q, "SHOW CREATE TABLE embedding_queue", nil)
	s, _ := ddl[0]["statement"].(string)
	if !strings.Contains(s, "ORDER BY (obs_id, level)") {
		t.Fatalf("ORDER BY must be (obs_id, level): %s", s)
	}
}

// Guard 0c of clickhouse.sql must abort on a legacy-key embedding_queue (and
// stay silent once the key is (obs_id, level)).
func TestLiveGuardAbortsOnLegacyQueueKey(t *testing.T) {
	_, q := liveStore(t, 4)
	ctx := context.Background()
	guard := `SELECT throwIf(count() > 0, 'embedding_queue has the legacy key (status, obs_id, level). Stop the embedding workers, run clickhouse_queue_migrate.sql once, then re-run this file.') FROM system.tables WHERE database = currentDatabase() AND name = 'embedding_queue' AND sorting_key != 'obs_id, level'`

	// No table yet: guard passes.
	if _, err := q.SelectMaps(ctx, "ginapse", guard, nil); err != nil {
		t.Fatalf("guard on fresh install must pass: %v", err)
	}
	liveExec(t, q, "CREATE TABLE embedding_queue (obs_id String, content_hash String, level LowCardinality(String), status LowCardinality(String) DEFAULT 'pending', attempts UInt32 DEFAULT 0, queued_at Int64 CODEC(DoubleDelta, ZSTD(1)), updated_at Int64 DEFAULT 0 CODEC(DoubleDelta, ZSTD(1))) ENGINE = ReplacingMergeTree(updated_at) ORDER BY (status, obs_id, level)")
	if _, err := q.SelectMaps(ctx, "ginapse", guard, nil); err == nil {
		t.Fatal("guard must abort on the legacy key")
	}
	liveApplyFile(t, q, filepath.Join("..", "..", "..", "migrations", "other-engines", "clickhouse_queue_migrate.sql"))
	if _, err := q.SelectMaps(ctx, "ginapse", guard, nil); err != nil {
		t.Fatalf("guard must pass after the migration: %v", err)
	}
}

func toFloat64(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int64:
		return float64(x)
	}
	return 0
}
