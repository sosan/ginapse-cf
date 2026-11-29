// Package chdb — in-process ClickHouse via chDB (embedded engine), ginapse's
// default backend. It reuses the clickhouse adapter wholesale by implementing
// clickhouse.Querier over database/sql + the chdb-go driver, so schema,
// queries and upsert semantics are identical to the remote ClickHouse backend.
//
// The engine is embedded in the binary by default (blank import in
// engine_embedded.go; extracted to a cache dir on first run). Build with
// -tags chdb_system_engine for a slim binary that loads the machine's libchdb
// instead (curl -sL https://lib.chdb.io | bash), or set CHDB_LIB_PATH.
//
// Config via env: CHDB_PATH (session dir, default ~/.ginapse/chdb),
// CHDB_DB (database, default "default"), CHDB_VECTOR_DIMS (override; default
// = active embedder dims).
package chdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	chdbdriver "github.com/chdb-io/chdb-go/v2/chdb/driver"

	"ginapse-go/internal/clickhouse"
)

type Config struct {
	Path       string // chDB session dir (persistent storage); "" → DefaultPath()
	Database   string // "" → "default"
	VectorDims int    // forwarded to the clickhouse store
	MaxConns   int    // pooled native sessions on the same path; default 4
}

// DefaultPath — $CHDB_PATH or ~/.ginapse/chdb.
func DefaultPath() string {
	if p := os.Getenv("CHDB_PATH"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "ginapse.chdb"
	}
	return filepath.Join(home, ".ginapse", "chdb")
}

// Open starts the embedded engine on cfg.Path and returns a clickhouse.Store
// over it (connectivity check + CREATE DATABASE + EnsureSchema included).
func Open(cfg Config) (*clickhouse.Store, error) {
	path := cfg.Path
	if path == "" {
		path = DefaultPath()
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, fmt.Errorf("chdb: create session dir %s: %w", path, err)
	}
	database := cfg.Database
	if database == "" {
		database = "default"
	}
	if database != "default" && !validIdentifier(database) {
		return nil, fmt.Errorf("chdb: invalid database name %q", database)
	}
	dsn := "session=" + path

	// Create the database up front on a plain handle: the pooled connector
	// below issues USE <database> on every new connection, which requires the
	// database to exist already.
	if database != "default" {
		pre, err := sql.Open("chdb", dsn)
		if err != nil {
			return nil, fmt.Errorf("chdb: open: %w", err)
		}
		if _, err := pre.Exec("CREATE DATABASE IF NOT EXISTS " + database); err != nil {
			pre.Close()
			return nil, fmt.Errorf("chdb: create database %q: %w", database, err)
		}
		pre.Close()
	}

	inner, err := chdbdriver.Driver{}.OpenConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("chdb: connector: %w", err)
	}
	db := sql.OpenDB(&useConnector{inner: inner, database: database})
	maxConns := cfg.MaxConns
	if maxConns <= 0 {
		maxConns = 4
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)

	q := &Querier{db: db}
	return clickhouse.NewWithQuerier(clickhouse.Config{
		Database:   database,
		VectorDims: cfg.VectorDims,
	}, q)
}

func validIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		b := value[i]
		if !((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_') {
			return false
		}
	}
	return true
}

// useConnector — every pooled connection is its own native chDB session, so
// the current database does not survive pool churn; issue USE on each Connect.
type useConnector struct {
	inner    driver.Connector
	database string
}

func (c *useConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if c.database != "" && c.database != "default" {
		ec, ok := conn.(driver.ExecerContext)
		if !ok {
			conn.Close()
			return nil, fmt.Errorf("chdb: connection does not support ExecContext")
		}
		if _, err := ec.ExecContext(ctx, "USE "+c.database, nil); err != nil {
			conn.Close()
			return nil, fmt.Errorf("chdb: USE %s: %w", c.database, err)
		}
	}
	return conn, nil
}

func (c *useConnector) Driver() driver.Driver { return c.inner.Driver() }

// Querier — clickhouse.Querier over database/sql + the chdb-go driver.
//
// The driver interpolates `?` placeholders positionally (go-sqlbuilder), so
// {name:Type} bound parameters are rewritten to `?` with typed args in
// left-to-right order. INSERT bodies are appended to the statement itself
// (chDB parses INSERT ... FORMAT JSONEachRow with inline data) and sent with
// no args, so `?` inside row data is never interpolated.
type Querier struct {
	db *sql.DB
}

var _ clickhouse.Querier = (*Querier)(nil)

func (q *Querier) Close() error { return q.db.Close() }

var (
	paramPattern = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*):([A-Za-z0-9_]+(?:\([^)]*\))?)\}`)
	formatTail   = regexp.MustCompile(`(?i)\s+FORMAT\s+[A-Za-z0-9_]+\s*$`)
)

// rewriteParams converts {name:Type} placeholders to `?` and builds the
// positional arg list, converting numeric types so the interpolator emits
// unquoted literals.
func rewriteParams(query string, params map[string]string) (string, []any, error) {
	if len(params) == 0 {
		return query, nil, nil
	}
	var args []any
	missing := map[string]bool{}
	for name := range params {
		missing[name] = true
	}
	out := paramPattern.ReplaceAllStringFunc(query, func(m string) string {
		sub := paramPattern.FindStringSubmatch(m)
		name, typ := sub[1], sub[2]
		raw, ok := params[name]
		if !ok {
			return m
		}
		delete(missing, name)
		args = append(args, convertParam(typ, raw))
		return "?"
	})
	if len(missing) > 0 {
		names := make([]string, 0, len(missing))
		for name := range missing {
			names = append(names, name)
		}
		return "", nil, fmt.Errorf("chdb: params not present in query: %s", strings.Join(names, ", "))
	}
	return out, args, nil
}

func convertParam(typ, raw string) any {
	base := typ
	if i := strings.IndexByte(base, '('); i >= 0 {
		base = base[:i]
	}
	switch {
	case strings.HasPrefix(base, "Int"), strings.HasPrefix(base, "UInt"):
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return n
		}
	case strings.HasPrefix(base, "Float"), base == "Decimal":
		if f, err := strconv.ParseFloat(raw, 64); err == nil {
			return f
		}
	}
	return raw
}

func (q *Querier) Exec(ctx context.Context, database, query string, params map[string]string) error {
	stmt, args, err := rewriteParams(query, params)
	if err != nil {
		return err
	}
	_, err = q.db.ExecContext(ctx, stmt, args...)
	return err
}

func (q *Querier) ExecData(ctx context.Context, database, query, data string) error {
	stmt := query
	if data != "" {
		stmt += "\n" + data
	}
	// No args on purpose: the JSONEachRow body may contain `?` characters.
	_, err := q.db.ExecContext(ctx, stmt)
	return err
}

func (q *Querier) SelectMaps(ctx context.Context, database, query string, params map[string]string) ([]map[string]any, error) {
	// The driver picks the wire format (Parquet); a FORMAT clause in the SQL
	// would conflict with it.
	query = formatTail.ReplaceAllString(query, "")
	stmt, args, err := rewriteParams(query, params)
	if err != nil {
		return nil, err
	}
	rows, err := q.db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, 8)
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(cols))
		for i, col := range cols {
			row[col] = normalizeVal(vals[i])
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (q *Querier) ScalarInt(ctx context.Context, database, query string, params map[string]string) (int64, error) {
	rows, err := q.SelectMaps(ctx, database, query, params)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	for _, v := range rows[0] {
		return toInt64(v), nil
	}
	return 0, nil
}

func normalizeVal(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	case bool:
		if x {
			return 1
		}
	}
	return 0
}
