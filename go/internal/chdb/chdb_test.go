package chdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	chdbdriver "github.com/chdb-io/chdb-go/v2/chdb/driver"
)

// ── fake driver: records statements, returns canned rows ─────────

type recordedCall struct {
	query string
	args  []driver.NamedValue
}

type fakeDriver struct {
	mu    sync.Mutex
	calls []recordedCall
	cols  []string
	rows  [][]driver.Value
}

var fake = &fakeDriver{}

func init() { sql.Register("chdbfake", fake) }

func (d *fakeDriver) Open(name string) (driver.Conn, error) { return &fakeConn{d: d}, nil }

type fakeConn struct{ d *fakeDriver }

func (c *fakeConn) Prepare(query string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *fakeConn) Close() error                              { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)                 { return nil, errors.New("no tx") }

func (c *fakeConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.d.mu.Lock()
	c.d.calls = append(c.d.calls, recordedCall{query, args})
	c.d.mu.Unlock()
	return driver.RowsAffected(0), nil
}

func (c *fakeConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.d.mu.Lock()
	c.d.calls = append(c.d.calls, recordedCall{query, args})
	cols, rows := c.d.cols, c.d.rows
	c.d.mu.Unlock()
	return &fakeRows{cols: cols, rows: rows}, nil
}

type fakeRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

func openFake(t *testing.T) *Querier {
	t.Helper()
	fake.mu.Lock()
	fake.calls = nil
	fake.mu.Unlock()
	db, err := sql.Open("chdbfake", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &Querier{db: db}
}

// lastCall — the chdb driver interpolates `?` itself (go-sqlbuilder), so at
// this level the query keeps `?` and the typed args travel separately.
func lastCall(t *testing.T) recordedCall {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.calls) == 0 {
		t.Fatal("no query recorded")
	}
	return fake.calls[len(fake.calls)-1]
}

// ── rewriteParams ────────────────────────────────────────────────

func TestRewriteParamsStringsAndNumbers(t *testing.T) {
	q, args, err := rewriteParams(
		"SELECT * FROM observations FINAL WHERE id = {id:String} LIMIT {k:UInt64} OFFSET {o:Int64} SCORE {s:Float64}",
		map[string]string{"id": "o'1", "k": "5", "o": "-3", "s": "0.5"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(q, "{") {
		t.Fatalf("placeholder left in query: %s", q)
	}
	if got := strings.Count(q, "?"); got != 4 {
		t.Fatalf("want 4 placeholders, got %d: %s", got, q)
	}
	if len(args) != 4 || args[0] != "o'1" || args[1] != int64(5) || args[2] != int64(-3) || args[3] != 0.5 {
		t.Fatalf("args = %#v", args)
	}
}

func TestRewriteParamsMissing(t *testing.T) {
	_, _, err := rewriteParams("SELECT {a:String}", map[string]string{"a": "1", "b": "2"})
	if err == nil || !strings.Contains(err.Error(), "b") {
		t.Fatalf("want missing-param error naming b, got %v", err)
	}
}

func TestRewriteParamsNone(t *testing.T) {
	q, args, err := rewriteParams("SELECT 1", nil)
	if err != nil || q != "SELECT 1" || args != nil {
		t.Fatalf("q=%q args=%v err=%v", q, args, err)
	}
}

// ── Querier over the fake driver ─────────────────────────────────

func TestExecRewritesParams(t *testing.T) {
	q := openFake(t)
	err := q.Exec(context.Background(), "default",
		"DELETE FROM observations WHERE id = {id:String} LIMIT {k:UInt64}",
		map[string]string{"id": "abc", "k": "5"})
	if err != nil {
		t.Fatal(err)
	}
	call := lastCall(t)
	if strings.Contains(call.query, "{") || !strings.Contains(call.query, "id = ?") || !strings.Contains(call.query, "LIMIT ?") {
		t.Fatalf("placeholders not rewritten: %s", call.query)
	}
	if len(call.args) != 2 || call.args[0].Value != "abc" || call.args[1].Value != int64(5) {
		t.Fatalf("args = %#v", call.args)
	}
}

func TestExecDataAppendsBodyVerbatim(t *testing.T) {
	q := openFake(t)
	body := "{\"id\":\"a?b\",\"v\":[1,2]}"
	err := q.ExecData(context.Background(), "default",
		"INSERT INTO t (id, v) FORMAT JSONEachRow", body)
	if err != nil {
		t.Fatal(err)
	}
	got := lastCall(t).query
	if !strings.Contains(got, "FORMAT JSONEachRow\n"+body) {
		t.Fatalf("body not appended verbatim: %q", got)
	}
	if len(lastCall(t).args) != 0 {
		t.Fatalf("ExecData must send no args (body may contain '?'): %#v", lastCall(t).args)
	}
}

func TestSelectMapsMapsRows(t *testing.T) {
	q := openFake(t)
	fake.mu.Lock()
	fake.cols = []string{"id", "n", "types"}
	fake.rows = [][]driver.Value{
		{"o1", int64(7), []any{"bugfix", "decision"}},
		{"o2", int64(0), []any{}},
	}
	fake.mu.Unlock()

	rows, err := q.SelectMaps(context.Background(), "default",
		"SELECT id, n, result_types AS types FROM search_log WHERE project = {p:String} FORMAT JSONEachRow",
		map[string]string{"p": "ginapse"})
	if err != nil {
		t.Fatal(err)
	}
	// FORMAT clause must be stripped (driver owns the wire format).
	call := lastCall(t)
	if strings.Contains(call.query, "FORMAT") {
		t.Fatalf("FORMAT not stripped: %s", call.query)
	}
	if !strings.Contains(call.query, "project = ?") || len(call.args) != 1 || call.args[0].Value != "ginapse" {
		t.Fatalf("param not rewritten: %s args=%#v", call.query, call.args)
	}
	if len(rows) != 2 || rows[0]["id"] != "o1" || rows[0]["n"] != int64(7) {
		t.Fatalf("rows = %#v", rows)
	}
	types, ok := rows[0]["types"].([]any)
	if !ok || len(types) != 2 || types[0] != "bugfix" {
		t.Fatalf("array column = %#v", rows[0]["types"])
	}
}

func TestScalarInt(t *testing.T) {
	q := openFake(t)
	fake.mu.Lock()
	fake.cols = []string{"count()"}
	fake.rows = [][]driver.Value{{int64(42)}}
	fake.mu.Unlock()
	n, err := q.ScalarInt(context.Background(), "default", "SELECT count() FROM observations", nil)
	if err != nil || n != 42 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

// ── live engine (opt-in: needs AVX2+ CPU; skipped by default) ────

func TestLiveEngine(t *testing.T) {
	if os.Getenv("GINAPSE_CHDB_LIVE") != "1" {
		t.Skip("set GINAPSE_CHDB_LIVE=1 to run against the real embedded engine (needs AVX2+)")
	}
	ctx := context.Background()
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
	defer db.Close()
	q := &Querier{db: db}

	if _, err := q.ScalarInt(ctx, "default", "SELECT 1", nil); err != nil {
		t.Fatal(err)
	}
	// Unqualified table must land in ginapse (USE per pooled connection).
	if err := q.Exec(ctx, "ginapse", "CREATE TABLE IF NOT EXISTS t (id String, n UInt64) ENGINE=MergeTree ORDER BY id", nil); err != nil {
		t.Fatal(err)
	}
	if err := q.ExecData(ctx, "ginapse", "INSERT INTO t (id, n) FORMAT JSONEachRow",
		"{\"id\":\"a\",\"n\":1}\n{\"id\":\"b\",\"n\":2}"); err != nil {
		t.Fatal(err)
	}
	rows, err := q.SelectMaps(ctx, "ginapse",
		"SELECT id, n FROM t WHERE n >= {min:UInt64} ORDER BY n", map[string]string{"min": "2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["id"] != "b" || rows[0]["n"] != int64(2) {
		t.Fatalf("rows = %#v", rows)
	}
}
