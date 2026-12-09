package clickhouse

import (
	"fmt"
	"os"
	"strconv"

	"ginapse-go/internal/core"
)

// Vectors implements core.Vectors over the four ClickHouse vector tables.
//
// It is a thin wrapper instead of methods on Store because core.Store and
// core.Vectors both declare Delete with different signatures
// (Delete(id, hard) vs Delete(ids)), which one Go type cannot satisfy.
type Vectors struct {
	store *Store
}

// Vectors returns the vector-store view of this ClickHouse instance.
func (s *Store) Vectors() *Vectors { return &Vectors{store: s} }

var _ core.Vectors = (*Vectors)(nil)

func (v *Vectors) Insert(id string, e core.EmbeddingMap) error {
	return v.store.insertVector(id, e)
}

func (v *Vectors) Query(embedding []float64, level string, topK int, threshold float64, hasThreshold bool) ([]core.VectorMatch, error) {
	return v.store.queryVector(embedding, level, topK, threshold, hasThreshold)
}

func (v *Vectors) Delete(ids []string) error {
	return v.store.deleteVectors(ids)
}

// insertVector — one row per palace level, in the level's vector table.
// The vector tables are plain MergeTree (ORDER BY obs_id): re-embedding an
// observation would duplicate its rows and the query would return it twice,
// so delete the existing rows first (lightweight DELETE).
func (s *Store) insertVector(id string, e core.EmbeddingMap) error {
	levels := map[string][]float64{
		"root": e.Root, "wing": e.Wing, "room": e.Room, "drawer": e.Drawer,
	}
	for _, level := range []string{"root", "wing", "room", "drawer"} {
		vector := levels[level]
		if len(vector) == 0 {
			continue
		}
		if len(vector) != s.dims {
			return fmt.Errorf("clickhouse: %s vector has %d dims; index expects %d (set CLICKHOUSE_VECTOR_DIMS / TEI_DIMS)", level, len(vector), s.dims)
		}
		if err := s.exec("DELETE FROM "+vectorTables[level]+" WHERE obs_id = {id:String}",
			map[string]string{"id": id}); err != nil {
			return err
		}
		// updated_at is the ReplacingMergeTree version: queryVector's
		// argMax(score, updated_at) uses it to ignore pre-merge stale rows.
		row := map[string]any{"obs_id": id, "vector": vector, "updated_at": nowMs()}
		if err := s.insertRows(vectorTables[level], []string{"obs_id", "vector", "updated_at"}, []map[string]any{row}); err != nil {
			return err
		}
	}
	return nil
}

// queryVector — cosine similarity. ClickHouse cosineDistance is a distance
// (lower = closer), so the score is 1 - distance, matching the other adapters
// (higher = better).
func (s *Store) queryVector(embedding []float64, level string, topK int, threshold float64, hasThreshold bool) ([]core.VectorMatch, error) {
	table, ok := s.tableFor(level)
	if !ok {
		return []core.VectorMatch{}, nil
	}
	if topK <= 0 || len(embedding) != s.dims {
		return []core.VectorMatch{}, nil
	}
	expr, vecHex, err := s.vectorLiteral(embedding)
	if err != nil {
		return nil, err
	}
	distance := fmt.Sprintf("1 - cosineDistance(vector, %s)", expr)
	params := map[string]string{"k": fmt.Sprint(topK), "vec": vecHex}
	var query string
	if s.ann {
		// Con índice HNSW: ORDER BY sobre la función de distancia del índice
		// (sin GROUP BY, que impediría usarlo). CH aplica el índice con
		// rescoring por defecto. Filas stale pre-merge pueden aparecer
		// duplicadas → dedup en Go (primera aparición = mejor score).
		query = fmt.Sprintf("SELECT obs_id, %s AS score FROM %s", distance, table)
		if hasThreshold {
			query += fmt.Sprintf(" WHERE %s >= {threshold:Float64}", distance)
			params["threshold"] = fmt.Sprintf("%g", threshold)
		}
		// fetch multiplier: más candidatos del índice antes del rescoring →
		// sube el recall del ANN (default CH = 1).
		mult := 5
		if raw := os.Getenv("CLICKHOUSE_FETCH_MULT"); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil && v > 0 {
				mult = v
			}
		}
		// SETTINGS no acepta parámetros nombrados en CH 25.8 → int validado directo.
		query += fmt.Sprintf(" ORDER BY cosineDistance(vector, %s) ASC LIMIT {k:UInt64} SETTINGS vector_search_index_fetch_multiplier = %d", expr, mult)
	} else {
		// Sin índice ANN: scan exacto. GROUP BY obs_id with argMax(...,
		// updated_at): ReplacingMergeTree rows from before a merge (or a
		// pending lightweight DELETE) are still visible without FINAL, and a
		// stale vector would otherwise win with distance 0. argMax keeps the
		// score of the newest version per observation.
		query = fmt.Sprintf("SELECT obs_id, argMax(%s, updated_at) AS score FROM %s", distance, table)
		if hasThreshold {
			query += fmt.Sprintf(" WHERE %s >= {threshold:Float64}", distance)
			params["threshold"] = fmt.Sprintf("%g", threshold)
		}
		query += " GROUP BY obs_id ORDER BY score DESC LIMIT {k:UInt64}"
	}

	rows, err := s.selectMaps(query, params)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]core.VectorMatch, 0, len(rows))
	for _, row := range rows {
		id := toString(row["obs_id"])
		if id == "" || (s.ann && seen[id]) {
			continue
		}
		seen[id] = true
		out = append(out, core.VectorMatch{ID: id, Score: toFloat64(row["score"])})
	}
	return out, nil
}

func (s *Store) deleteVectors(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	params := map[string]string{}
	placeholders := make([]string, 0, len(ids))
	for i, id := range ids {
		name := fmt.Sprintf("id%d", i)
		params[name] = id
		placeholders = append(placeholders, "{"+name+":String}")
	}
	list := joinComma(placeholders)
	for _, level := range []string{"root", "wing", "room", "drawer"} {
		if err := s.exec("DELETE FROM "+vectorTables[level]+" WHERE obs_id IN ("+list+")", params); err != nil {
			return err
		}
	}
	return nil
}
