//go:build duckdb

package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"ginapse-go/internal/core"
)

// duckDBVectors — core.Vectors over the in-table `vectors` table
// (obs_id, level, vec DOUBLE[]). Cosine via list_cosine_similarity; brute-force
// scan (no ANN index — DuckDB's vss extension needs a network install).
type duckDBVectors struct {
	db     *sql.DB
	dims   int64
	duckIR bool
}

var _ core.Vectors = (*duckDBVectors)(nil)

// Vectors returns the vector port of the same DuckDB file.
func (s *DuckDBStore) Vectors() core.Vectors {
	return &duckDBVectors{db: s.db, dims: s.dims, duckIR: s.duckIR}
}

// ddVecLiteral renders a []float64 as a DuckDB DOUBLE[] literal (floats only,
// no injection surface).
func ddVecLiteral(v []float64) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, f := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(f, 'g', -1, 64))
	}
	b.WriteByte(']')
	return b.String()
}

func (v *duckDBVectors) Insert(id string, e core.EmbeddingMap) error {
	levels := map[string][]float64{"root": e.Root, "wing": e.Wing, "room": e.Room, "drawer": e.Drawer}
	for level, vec := range levels {
		if len(vec) == 0 {
			continue
		}
		stmt := `INSERT OR REPLACE INTO vectors (obs_id, level, vec) VALUES (?, ?, ?::DOUBLE[])`
		if v.duckIR {
			stmt = duckIRInsertSQL(v.dims)
		}
		if _, err := v.db.Exec(stmt, id, level, ddVecLiteral(vec)); err != nil {
			return fmt.Errorf("duckdb: insert vector %s/%s: %w", id, level, err)
		}
	}
	return nil
}

func (v *duckDBVectors) Query(embedding []float64, level string, topK int, threshold float64, hasThreshold bool) ([]core.VectorMatch, error) {
	if len(embedding) == 0 || topK <= 0 {
		return []core.VectorMatch{}, nil
	}
	lit := ddVecLiteral(embedding)
	var query string
	var args []any
	if v.duckIR {
		query = duckIRQuerySQL(v.dims, hasThreshold)
		args = []any{lit, level}
		if hasThreshold {
			args = append(args, lit, threshold)
		}
		args = append(args, lit) // ORDER BY array_cosine_distance(vec, ?)
	} else {
		query = `SELECT obs_id, list_cosine_similarity(vec, ?::DOUBLE[]) AS score FROM vectors WHERE level = ?`
		args = []any{lit, level}
		if hasThreshold {
			query += ` AND list_cosine_similarity(vec, ?::DOUBLE[]) >= ?`
			args = append(args, lit, threshold)
		}
		query += ` ORDER BY score DESC LIMIT ?`
	}
	args = append(args, topK)
	rows, err := v.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.VectorMatch{}
	for rows.Next() {
		var m core.VectorMatch
		if err := rows.Scan(&m.ID, &m.Score); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (v *duckDBVectors) Delete(ids []string) error {
	table := "vectors"
	if v.duckIR {
		table = duckIRVectorTable
	}
	for _, id := range ids {
		if _, err := v.db.Exec(`DELETE FROM `+table+` WHERE obs_id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// EmbedderVersion — vector_meta stamping (drift detection).
func (s *DuckDBStore) EmbedderVersion() (string, error) {
	var version string
	err := s.db.QueryRow(`SELECT value FROM vector_meta WHERE key = 'embedder_version'`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return version, nil
}

func (s *DuckDBStore) SetEmbedderVersion(version string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO vector_meta (key, value) VALUES ('embedder_version', ?)`, version)
	return err
}

// StaleDimsIDs — observation ids whose stored vectors have dims ≠ currentDims.
func (s *DuckDBStore) StaleDimsIDs(currentDims int64) ([]string, error) {
	table := "vectors"
	if s.duckIR {
		table = duckIRVectorTable
	}
	rows, err := s.db.Query(`SELECT DISTINCT obs_id FROM `+table+` WHERE len(vec) <> ? ORDER BY obs_id`, currentDims)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
