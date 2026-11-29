package clickhouse

import "context"

// Querier is the transport behind Store. Two implementations:
//
//	httpQuerier — remote ClickHouse over the HTTP API (see http.go)
//	chdb.Querier — in-process embedded ClickHouse via chDB (go/internal/chdb)
//
// All methods take the target database explicitly because a pooled
// connection (chDB) does not reliably keep a `USE`d database.
type Querier interface {
	// Exec runs a statement (DDL, DELETE, parameterized query) and discards
	// any result.
	Exec(ctx context.Context, database, query string, params map[string]string) error
	// ExecData runs `query` (typically INSERT ... FORMAT JSONEachRow) with
	// `data` as the request body.
	ExecData(ctx context.Context, database, query, data string) error
	// SelectMaps runs a SELECT and returns rows as maps. The query must not
	// carry a FORMAT clause; each implementation picks its own wire format.
	SelectMaps(ctx context.Context, database, query string, params map[string]string) ([]map[string]any, error)
	// ScalarInt runs a query expected to return a single numeric value.
	ScalarInt(ctx context.Context, database, query string, params map[string]string) (int64, error)
}

// NewWithQuerier builds a Store over any Querier (chDB in-process, tests).
// It mirrors Open: connectivity check, database creation, EnsureSchema.
func NewWithQuerier(cfg Config, q Querier) (*Store, error) {
	if cfg.Database == "" {
		cfg.Database = "default"
	}
	if cfg.VectorDims <= 0 {
		cfg.VectorDims = 768
	}
	s := &Store{database: cfg.Database, dims: cfg.VectorDims, q: q}
	if _, err := s.scalarIntIn("default", "SELECT 1"); err != nil {
		return nil, err
	}
	if s.database != "default" {
		if !validIdentifier(s.database) {
			return nil, errInvalidDatabase(s.database)
		}
		if err := s.execIn("default", "CREATE DATABASE IF NOT EXISTS "+s.database); err != nil {
			return nil, err
		}
	}
	if err := s.EnsureSchema(); err != nil {
		return nil, err
	}
	return s, nil
}
