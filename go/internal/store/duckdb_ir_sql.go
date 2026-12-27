package store

import "fmt"

// SQL del índice vectorial DuckIR (DUCKIR_VSS). DuckIR solo indexa columnas
// FLOAT[d] de tamaño fijo, por lo que se usa una tabla dedicada con las dims
// del embedder activo, dejando intacta la tabla vectors (DOUBLE[]) para el
// modo sin DuckIR / fallback.
const (
	duckIRVectorTable = "vectors_duckir"
	duckIRIndexName   = "vec_duckir_idx"
)

func duckIRTableDDL(dims int64) string {
	return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
  obs_id TEXT NOT NULL,
  level  TEXT NOT NULL CHECK(level IN ('root','wing','room','drawer')),
  vec    FLOAT[%d] NOT NULL,
  PRIMARY KEY (obs_id, level)
)`, duckIRVectorTable, dims)
}

func duckIRIndexDDL() string {
	return fmt.Sprintf(
		"CREATE INDEX IF NOT EXISTS %s ON %s USING DUCKIR_VSS (vec) WITH (metric = 'cosine', quantization = 'u8')",
		duckIRIndexName, duckIRVectorTable)
}

func duckIRInsertSQL(dims int64) string {
	return fmt.Sprintf("INSERT OR REPLACE INTO %s (obs_id, level, vec) VALUES (?, ?, ?::FLOAT[%d])",
		duckIRVectorTable, dims)
}

func duckIRQuerySQL(dims int64, hasThreshold bool) string {
	dist := fmt.Sprintf("array_cosine_distance(vec, ?::FLOAT[%d])", dims)
	q := "SELECT obs_id, 1 - " + dist + " AS score FROM " + duckIRVectorTable + " WHERE level = ?"
	if hasThreshold {
		q += " AND 1 - " + dist + " >= ?"
	}
	return q + " ORDER BY " + dist + " ASC LIMIT ?"
}
