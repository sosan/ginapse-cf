//go:build !duckdb

package store

import "errors"

// OpenDuckDB — slim-build stub: the embedded DuckDB backend needs CGO and the
// bundled libduckdb, so it is compiled only with -tags duckdb.
func OpenDuckDB(cfg DuckDBConfig) (DuckDBBackend, error) {
	return nil, errors.New("ginapse-go was built without -tags duckdb; rebuild with `go build -tags duckdb ./cmd/ginapse` to use GINAPSE_BACKEND=duckdb (default backends chdb/local need no extra tags)")
}
