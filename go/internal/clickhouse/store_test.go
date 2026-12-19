package clickhouse

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ginapse-go/internal/core"
)

// chFake — minimal ClickHouse HTTP emulator. It answers a handful of queries
// used by the adapter and records inserts so tests can assert on them.
type chFake struct {
	rows        map[string][]map[string]any // query substring -> rows
	inserts     []chInsert
	statements  []string
	lastSQL     string
	lastBody    string
	bodyByTable map[string]string
}

type chInsert struct {
	table   string
	columns []string
	rows    []map[string]any
}

func (f *chFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		query := r.URL.Query().Get("query")
		f.lastSQL = body
		f.lastBody = body
		if query == "" {
			query = body
		}

		switch {
		case strings.HasPrefix(query, "SELECT 1"):
			fmt.Fprint(w, `{"1":1}`)
		case strings.HasPrefix(query, "ALTER TABLE"), strings.HasPrefix(query, "CREATE TABLE"),
			strings.HasPrefix(query, "CREATE DATABASE"), strings.HasPrefix(query, "CREATE VIEW"),
			strings.HasPrefix(query, "CREATE OR REPLACE VIEW"), strings.HasPrefix(query, "DROP MATERIALIZED VIEW"),
			strings.HasPrefix(query, "DELETE FROM"):
			f.statements = append(f.statements, query)
			f.lastSQL = query
			fmt.Fprint(w, "")
		case strings.HasPrefix(query, "INSERT INTO "):
			f.recordInsert(query, body)
			fmt.Fprint(w, "")
		case strings.HasPrefix(query, "SELECT"):
			f.answerSelect(query, w)
		default:
			http.Error(w, "unexpected query: "+query, http.StatusBadRequest)
		}
	}))
}

func (f *chFake) recordInsert(query, body string) {
	open := strings.Index(query, "INSERT INTO ")
	paren := strings.Index(query, "(")
	closeParen := strings.Index(query, ")")
	if open < 0 || paren < 0 || closeParen < 0 {
		return
	}
	table := strings.TrimSpace(query[open+len("INSERT INTO ") : paren])
	cols := strings.Split(query[paren+1:closeParen], ",")
	for i := range cols {
		cols[i] = strings.TrimSpace(cols[i])
	}
	insert := chInsert{table: table, columns: cols}
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err == nil {
			insert.rows = append(insert.rows, row)
		}
	}
	f.inserts = append(f.inserts, insert)
	if f.bodyByTable == nil {
		f.bodyByTable = map[string]string{}
	}
	f.bodyByTable[table] = body
}

func (f *chFake) answerSelect(query string, w http.ResponseWriter) {
	for key, rows := range f.rows {
		if strings.Contains(query, key) {
			for _, row := range rows {
				encoded, _ := json.Marshal(row)
				fmt.Fprintln(w, string(encoded))
			}
			return
		}
	}
	// Empty result is a valid ClickHouse answer.
}

func (f *chFake) lastInsert(t *testing.T) chInsert {
	t.Helper()
	if len(f.inserts) == 0 {
		t.Fatal("no insert recorded")
	}
	return f.inserts[len(f.inserts)-1]
}

func (f *chFake) insertFor(t *testing.T, table string) chInsert {
	t.Helper()
	for i := len(f.inserts) - 1; i >= 0; i-- {
		if f.inserts[i].table == table {
			return f.inserts[i]
		}
	}
	t.Fatalf("no insert recorded for table %q (got %v)", table, func() []string {
		tables := make([]string, 0, len(f.inserts))
		for _, ins := range f.inserts {
			tables = append(tables, ins.table)
		}
		return tables
	}())
	return chInsert{}
}

func newStore(t *testing.T, fake *chFake) *Store {
	t.Helper()
	server := fake.server(t)
	t.Cleanup(server.Close)
	s, err := Open(Config{URL: server.URL, Database: "ginapse", VectorDims: 3})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenRunsCompatibilitySchema(t *testing.T) {
	fake := &chFake{}
	newStore(t, fake)
	joined := strings.Join(fake.statements, "\n")
	for _, needle := range []string{"superseded_by", "saliency", "pinned", "last_activity", "CREATE TABLE IF NOT EXISTS beliefs"} {
		if !strings.Contains(joined, needle) {
			t.Errorf("compatibility schema missing %q", needle)
		}
	}
}

func TestSaveEmitsOrderedColumns(t *testing.T) {
	fake := &chFake{}
	s := newStore(t, fake)
	obs := core.Observation{
		ID: "obs-1", Title: "Title", Type: core.ObsLearning, Content: "Body",
		Scope: "project", Project: "demo", SessionID: "sess", Privacy: "public",
		ContentHash: "hash", Strength: 0.9, CreatedAt: 10, UpdatedAt: 11,
	}
	if _, err := s.Save(obs); err != nil {
		t.Fatal(err)
	}
	insert := fake.insertFor(t, "observations")
	if insert.table != "observations" {
		t.Fatalf("table = %s", insert.table)
	}
	if len(insert.rows) != 1 {
		t.Fatalf("rows = %d", len(insert.rows))
	}
	row := insert.rows[0]
	if row["id"] != "obs-1" || row["title"] != "Title" || row["content"] != "Body" {
		t.Fatalf("row = %#v", row)
	}
	if row["verbatim"] != "" || row["deleted_at"] != float64(0) {
		t.Fatalf("nulls should become empty strings / 0: %#v", row)
	}
	if row["pinned"] != float64(0) {
		t.Fatalf("pinned = %#v", row["pinned"])
	}
	// Body key order must match the column clause (positional-safe insert).
	firstKey := strings.SplitN(strings.TrimPrefix(fake.bodyByTable["observations"], "{"), ":", 2)[0]
	if strings.Trim(firstKey, `"`) != insert.columns[0] {
		t.Fatalf("body starts with %q, column clause %q", firstKey, insert.columns[0])
	}
}

func TestUpdateMergesAndReinserts(t *testing.T) {
	fake := &chFake{rows: map[string][]map[string]any{
		"FROM observations FINAL WHERE id": {{
			"id": "obs-1", "title": "Old", "type": "learning", "content": "Body",
			"verbatim": "", "topic_key": "", "scope": "project", "project": "demo",
			"room": "", "session_id": "sess", "agent": "", "prompt_context": "",
			"privacy": "public", "content_hash": "hash", "strength": 0.4,
			"access_count": 2, "last_accessed": 5, "archived_at": 0,
			"duplicate_count": 0, "revision_count": 0, "last_seen_at": 0,
			"deleted_at": 0, "created_at": 10, "updated_at": 11,
			"saliency": 0.2, "pinned": 0, "relation_degree": 0,
			"contradiction_count": 0, "project_centrality": 0, "evidence_count": 1,
			"merged_from": "", "superseded_by": "",
		}},
	}}
	s := newStore(t, fake)
	if err := s.Update("obs-1", map[string]any{"title": "New", "strength": 0.7}); err != nil {
		t.Fatal(err)
	}
	row := fake.insertFor(t, "observations").rows[0]
	if row["title"] != "New" || row["strength"] != 0.7 {
		t.Fatalf("patch not applied: %#v", row)
	}
	if row["content"] != "Body" || row["access_count"] != float64(2) {
		t.Fatalf("untouched columns lost: %#v", row)
	}
	if row["updated_at"] == float64(11) {
		t.Fatalf("updated_at not bumped: %#v", row["updated_at"])
	}
}

// State-only writes (decay/archive) must PRESERVE the read updated_at: only
// content changes bump the ReplacingMergeTree version, otherwise a stale
// access write overwrites a newer concurrent edit (lost update, chDB 26.11).
func TestUpdateDecayPreservesVersion(t *testing.T) {
	fake := &chFake{rows: map[string][]map[string]any{
		"FROM observations FINAL WHERE id": {{
			"id": "obs-1", "title": "Old", "type": "learning", "content": "Body",
			"verbatim": "", "topic_key": "", "scope": "project", "project": "demo",
			"room": "", "session_id": "sess", "agent": "", "prompt_context": "",
			"privacy": "public", "content_hash": "hash", "strength": 0.4,
			"access_count": 2, "last_accessed": 5, "archived_at": 0,
			"duplicate_count": 0, "revision_count": 0, "last_seen_at": 0,
			"deleted_at": 0, "created_at": 10, "updated_at": 11,
			"saliency": 0.2, "pinned": 0, "relation_degree": 0,
			"contradiction_count": 0, "project_centrality": 0, "evidence_count": 1,
			"merged_from": "", "superseded_by": "",
		}},
	}}
	s := newStore(t, fake)
	if err := s.UpdateDecay("obs-1", 0.5, 3, 99); err != nil {
		t.Fatal(err)
	}
	row := fake.insertFor(t, "observations").rows[0]
	if row["access_count"] != float64(3) || row["last_accessed"] != float64(99) || row["strength"] != 0.5 {
		t.Fatalf("decay fields not applied: %#v", row)
	}
	if row["updated_at"] != float64(11) {
		t.Fatalf("UpdateDecay must keep the read updated_at (11), got %#v — lost-update hazard", row["updated_at"])
	}
	if err := s.Archive("obs-1"); err != nil {
		t.Fatal(err)
	}
	if row := fake.insertFor(t, "observations").rows[0]; row["updated_at"] != float64(11) {
		t.Fatalf("Archive must keep the read updated_at (11), got %#v", row["updated_at"])
	}
}

func TestSearchBuildsParamsAndNormalizesScore(t *testing.T) {
	fake := &chFake{rows: map[string][]map[string]any{
		"FROM observations FINAL": {{
			"id": "obs-1", "title": "Postgres notes", "type": "learning",
			"content": "Postgres and Qdrant", "scope": "project", "project": "demo",
			"session_id": "s", "privacy": "public", "content_hash": "h",
			"strength": 0.8, "created_at": 10, "updated_at": 11, "_score": 3,
		}},
	}}
	s := newStore(t, fake)
	project := "demo"
	results, err := s.Search("Postgres Qdrant", core.SearchOpts{Project: &project, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d", len(results))
	}
	if results[0].Score != 0.5 { // 3 / (2 terms * 3)
		t.Fatalf("score = %v", results[0].Score)
	}
	if results[0].Excerpt == "" || results[0].Sources[0] != "fts5" {
		t.Fatalf("result = %#v", results[0])
	}
	if !strings.Contains(fake.lastSQL, "{t0:String}") || !strings.Contains(fake.lastSQL, "{t1:String}") {
		t.Fatalf("terms not parameterized: %s", fake.lastSQL)
	}
}

func TestVectorDimsMismatchIsRejected(t *testing.T) {
	fake := &chFake{}
	s := newStore(t, fake)
	err := s.insertVector("obs-1", core.EmbeddingMap{Root: []float64{1, 2}})
	if err == nil || !strings.Contains(err.Error(), "dims") {
		t.Fatalf("error = %v", err)
	}
}

func TestVectorQueryUsesCosineAndThreshold(t *testing.T) {
	fake := &chFake{rows: map[string][]map[string]any{
		"FROM vectors_drawer": {{"obs_id": "obs-1", "score": 0.93}},
	}}
	s := newStore(t, fake)
	matches, err := s.queryVector([]float64{0.1, 0.2, 0.3}, "drawer", 4, 0.5, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].ID != "obs-1" || matches[0].Score != 0.93 {
		t.Fatalf("matches = %#v", matches)
	}
	if !strings.Contains(fake.lastSQL, "cosineDistance") || !strings.Contains(fake.lastSQL, "vectors_drawer") {
		t.Fatalf("query = %s", fake.lastSQL)
	}
	// Con índice ANN (s.ann=true tras EnsureSchema con dims): ORDER BY sobre
	// la función de distancia del índice, sin GROUP BY (dedup en Go).
	if !s.ann {
		t.Fatalf("ann should be enabled after EnsureSchema with VectorDims")
	}
	if !strings.Contains(fake.lastSQL, "ORDER BY cosineDistance(vector,") || strings.Contains(fake.lastSQL, "GROUP BY") {
		t.Fatalf("ANN query must order by index distance without GROUP BY: %s", fake.lastSQL)
	}

	// Sin índice ANN: scan exacto con argMax(..., updated_at) — a stale
	// pre-merge row must not win with distance 0 when the observation was
	// re-embedded (no FINAL on vectors).
	s.ann = false
	fake.lastSQL = ""
	if _, err := s.queryVector([]float64{0.1, 0.2, 0.3}, "drawer", 4, 0.5, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fake.lastSQL, "argMax(") || !strings.Contains(fake.lastSQL, "updated_at") {
		t.Fatalf("exact query must dedup by newest version: %s", fake.lastSQL)
	}
}

func TestEnsureSchemaWeakViewMatchesPGPredicate(t *testing.T) {
	fake := &chFake{}
	newStore(t, fake)
	joined := strings.Join(fake.statements, "\n")
	for _, want := range []string{
		"CREATE OR REPLACE VIEW weak_observations", "pinned = 0", "superseded_by = ''",
		"strength < 0.5", "saliency < 0.3",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("weak_observations definition missing %q", want)
		}
	}
}

func TestVectorDeleteUsesBoundIDs(t *testing.T) {
	fake := &chFake{}
	s := newStore(t, fake)
	if err := s.deleteVectors([]string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fake.lastSQL, "{id0:String}") || !strings.Contains(fake.lastSQL, "{id1:String}") {
		t.Fatalf("ids not parameterized: %s", fake.lastSQL)
	}
}

func TestBeliefRoundTripParsesJSONArrays(t *testing.T) {
	fake := &chFake{rows: map[string][]map[string]any{
		"FROM beliefs FINAL WHERE id": {{
			"id": "b1", "project": "demo", "statement": "S", "confidence": 0.9,
			"evidence_ids": `["o1","o2"]`, "contradicted_by": `[]`, "pinned": 1,
			"created_at": 1, "updated_at": 2, "deleted_at": 0,
		}},
	}}
	s := newStore(t, fake)
	belief, found, err := s.GetBelief("b1")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if len(belief.EvidenceIDs) != 2 || !belief.Pinned || belief.DeletedAt != nil {
		t.Fatalf("belief = %#v", belief)
	}
}

func TestUpdateBeliefSerializesArrays(t *testing.T) {
	fake := &chFake{rows: map[string][]map[string]any{
		"FROM beliefs FINAL WHERE id": {{
			"id": "b1", "project": "demo", "statement": "S", "confidence": 0.5,
			"evidence_ids": `[]`, "contradicted_by": `[]`, "pinned": 0,
			"created_at": 1, "updated_at": 2, "deleted_at": 0,
		}},
	}}
	s := newStore(t, fake)
	if err := s.UpdateBelief("b1", map[string]any{"evidence_ids": []string{"o1"}}); err != nil {
		t.Fatal(err)
	}
	row := fake.insertFor(t, "beliefs").rows[0]
	if row["evidence_ids"] != `["o1"]` {
		t.Fatalf("evidence_ids = %#v", row["evidence_ids"])
	}
}

func TestExecRawRejectsArgs(t *testing.T) {
	fake := &chFake{}
	s := newStore(t, fake)
	if err := s.ExecRaw("SELECT 1", 1); err == nil {
		t.Fatal("ExecRaw accepted positional args")
	}
}
