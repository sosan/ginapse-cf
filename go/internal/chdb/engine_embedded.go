//go:build !chdb_system_engine

package chdb

// Blank import: the ClickHouse engine travels inside the binary and is
// extracted to a cache directory on first run, so the default build needs
// nothing installed on the target machine. CHDB_LIB_PATH still wins when set.
// Build with -tags chdb_system_engine for a slim binary that loads the
// machine's libchdb instead (curl -sL https://lib.chdb.io | bash).
import _ "github.com/chdb-io/chdb-go/lib/embedded"
