//go:build chdb_system_engine

package chdb

// Slim build (-tags chdb_system_engine): no engine embedded in the binary.
// The chdb-go driver loads libchdb from the machine at runtime — install it
// with `curl -sL https://lib.chdb.io | bash` — or point CHDB_LIB_PATH at any
// libchdb shared library.
