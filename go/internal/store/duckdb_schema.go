package store

import (
	"os"
	"path/filepath"

	_ "embed"

	"ginapse-go/internal/core"
)

//go:embed duckdb_schema.sql
var DuckDBSchemaSQL string

// DuckDBConfig — embedded DuckDB backend config.
type DuckDBConfig struct {
	Path   string // database file; "" → DefaultDuckDBPath()
	Dims   int64  // embedder dims, required when DuckIR is enabled (FLOAT[d])
	DuckIR bool   // activar índice DUCKIR_VSS (fallback a DOUBLE[] si no carga)
}

// DuckDBBackend — the embedded DuckDB adapter surface: the relational Store
// port plus in-table vectors (DOUBLE[] + list_cosine_similarity, o FLOAT[d] +
// DUCKIR_VSS cuando DuckIR está activo), embedder version stamping and the
// stale-dims probe. Implemented by DuckDBStore under
// the `duckdb` build tag; the default (slim, pure-Go) build returns an error
// from OpenDuckDB instead.
type DuckDBBackend interface {
	core.Store
	Vectors() core.Vectors
	core.VectorMeta
	core.StaleDimsProbe
	Close() error
}

// DefaultDuckDBPath — $DUCKDB_PATH overrides; otherwise the database file lives
// next to the binary in a data/ folder: <dir-of-binary>/data/ginapse.duckdb.
func DefaultDuckDBPath() string {
	if p := os.Getenv("DUCKDB_PATH"); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		return filepath.Join(filepath.Dir(exe), "data", "ginapse.duckdb")
	}
	return "ginapse.duckdb"
}
