//go:build duckdb

// DuckDBStore — embedded DuckDB adapter for the core Store port (build with
// -tags duckdb; the default slim build returns an error from OpenDuckDB).
// Single-file OLAP store: the ginapse-go binary applies duckdb_schema.sql
// automatically on startup. FTS is tokenized LIKE matching in Go (DuckDB has
// no tsvector); vectors live in-table as DOUBLE[] (o FLOAT[d] + DUCKIR_VSS
// cuando DuckIR está activo; ver duckdb_vectors.go).
package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "github.com/duckdb/duckdb-go/v2"

	"ginapse-go/internal/core"
)

// DuckDBStore implements core.Store over an embedded DuckDB file.
type DuckDBStore struct {
	db     *sql.DB
	dims   int64
	duckIR bool
}

var _ core.Store = (*DuckDBStore)(nil)
var _ DuckDBBackend = (*DuckDBStore)(nil)

// OpenDuckDB opens (creating if needed) the DuckDB file at cfg.Path and applies
// the embedded schema. DuckDB is single-writer: the pool is pinned to one
// connection.
func OpenDuckDB(cfg DuckDBConfig) (DuckDBBackend, error) {
	path := cfg.Path
	if path == "" {
		path = DefaultDuckDBPath()
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("duckdb: create db dir %s: %w", dir, err)
		}
	}
	db, err := sql.Open("duckdb", path)
	if err != nil {
		return nil, fmt.Errorf("duckdb: open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("duckdb: ping %s: %w", path, err)
	}
	if err := execDuckDBSchema(db, DuckDBSchemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("duckdb: apply schema: %w", err)
	}
	duckIR := false
	if cfg.DuckIR {
		if cfg.Dims <= 0 {
			_ = db.Close()
			return nil, fmt.Errorf("duckdb: DuckIR requiere Dims > 0")
		}
		if err := initDuckIR(db, cfg.Dims); err != nil {
			fmt.Fprintf(os.Stderr, "[ginapse-go] duckir no disponible (%v); fallback a DOUBLE[] + scan exacto\n", err)
		} else {
			duckIR = true
			fmt.Fprintf(os.Stderr, "[ginapse-go] duckir activo: %s (%dd, cosine/u8)\n", duckIRVectorTable, cfg.Dims)
		}
	}
	return &DuckDBStore{db: db, dims: cfg.Dims, duckIR: duckIR}, nil
}

// initDuckIR instala/carga la extensión de comunidad y crea la tabla FLOAT[d]
// con su índice DUCKIR_VSS. Cualquier error (sin red, plataforma sin build)
// devuelve error para que OpenDuckDB haga fallback sin romper el backend.
func initDuckIR(db *sql.DB, dims int64) error {
	for _, stmt := range []string{
		"INSTALL duckir FROM community",
		"LOAD duckir",
		duckIRTableDDL(dims),
		duckIRIndexDDL(),
	} {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("%q: %w", stmt, err)
		}
	}
	return nil
}

// execDuckDBSchema runs a multi-statement SQL script: comment lines are
// stripped first (a ';' inside a comment would break naive splitting), then
// statements are split on ';' and executed one by one.
func execDuckDBSchema(db *sql.DB, schema string) error {
	var lines []string
	for _, ln := range strings.Split(schema, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(ln), "--") {
			lines = append(lines, ln)
		}
	}
	for _, stmt := range strings.Split(strings.Join(lines, "\n"), ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("%w\nstatement: %.200s", err, stmt)
		}
	}
	return nil
}

// Close releases the connection pool.
func (s *DuckDBStore) Close() error { return s.db.Close() }

func (s *DuckDBStore) queryObservation(query string, args ...any) (core.Observation, bool, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return core.Observation{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return core.Observation{}, false, err
		}
		return core.Observation{}, false, nil
	}
	o, err := scanPGObservation(rows)
	return o, err == nil, err
}

func ddPatch(table, idColumn, id string, patch map[string]any, omitID bool) (string, []any, error) {
	keys := make([]string, 0, len(patch))
	for key := range patch {
		if omitID && key == idColumn {
			continue
		}
		if !validPGIdentifier(key) {
			return "", nil, fmt.Errorf("invalid SQL column %q", key)
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return "", nil, nil
	}
	sets := make([]string, 0, len(keys))
	args := make([]any, 0, len(keys)+1)
	for _, key := range keys {
		sets = append(sets, key+" = ?")
		args = append(args, patch[key])
	}
	args = append(args, id)
	return fmt.Sprintf("UPDATE %s SET %s WHERE %s = ?", table, strings.Join(sets, ", "), idColumn), args, nil
}

func (s *DuckDBStore) Save(o core.Observation) (core.SaveResult, error) {
	_, err := s.db.Exec(`INSERT INTO observations (
		id, title, type, content, verbatim, topic_key, scope, project, room, session_id,
		agent, prompt_context, privacy, content_hash, strength, access_count, last_accessed,
		archived_at, saliency, pinned, relation_degree, contradiction_count, project_centrality,
		evidence_count, merged_from, duplicate_count, revision_count, last_seen_at, deleted_at,
		created_at, updated_at, parent_id
	) VALUES (
		?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,
		?,?,?,?,?,?,?,?
	)`, o.ID, o.Title, o.Type, o.Content, o.Verbatim, pgEmptyAsNull(o.TopicKey), o.Scope, o.Project,
		o.Room, o.SessionID, o.Agent, o.PromptContext, o.Privacy, o.ContentHash, o.Strength,
		o.AccessCount, o.LastAccessed, o.ArchivedAt, o.Saliency, o.Pinned, o.RelationDegree,
		o.ContradictionCount, o.ProjectCentrality, o.EvidenceCount, nil, o.DuplicateCnt,
		o.RevisionCnt, o.LastSeenAt, o.DeletedAt, o.CreatedAt, o.UpdatedAt, pgEmptyAsNull(o.ParentID))
	if err != nil {
		return core.SaveResult{}, err
	}
	return core.SaveResult{ID: o.ID, Status: "saved"}, nil
}

func (s *DuckDBStore) Update(id string, patch map[string]any) error {
	query, args, err := ddPatch("observations", "id", id, patch, true)
	if err != nil || query == "" {
		return err
	}
	_, err = s.db.Exec(query, args...)
	return err
}

func (s *DuckDBStore) Delete(id string, hard bool) error {
	if hard {
		_, err := s.db.Exec("DELETE FROM observations WHERE id = ?", id)
		return err
	}
	_, err := s.db.Exec("UPDATE observations SET deleted_at = ? WHERE id = ?", pgNow(), id)
	return err
}

func (s *DuckDBStore) GetByID(id string) (core.Observation, bool, error) {
	return s.queryObservation("SELECT * FROM observations WHERE id = ?", id)
}

func (s *DuckDBStore) GetAll(project string, limit int64) ([]core.Observation, error) {
	if limit <= 0 {
		limit = 1000 // paridad con ClickHouse: 0 = default, no LIMIT 0
	}
	if project != "" {
		rows, err := s.db.Query("SELECT * FROM observations WHERE project = ? AND deleted_at IS NULL LIMIT ?", project, limit)
		if err != nil {
			return nil, err
		}
		return pgRowsObservations(rows)
	}
	rows, err := s.db.Query("SELECT * FROM observations WHERE deleted_at IS NULL LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *DuckDBStore) Search(query string, opts core.SearchOpts) ([]core.SearchResult, error) {
	if query == "*" {
		return s.searchAll(opts)
	}
	// DuckDB has no tsvector: tokenized LIKE matching. Each whitespace-separated
	// term must appear in title or content; rank = matched term count.
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return s.searchAll(opts)
	}
	like := make([]string, 0, len(terms))
	args := []any{}
	for _, term := range terms {
		like = append(like, "(LOWER(o.title) LIKE ? OR LOWER(o.content) LIKE ?)")
		args = append(args, "%"+term+"%", "%"+term+"%")
	}
	conditions := []string{"o.deleted_at IS NULL", "(" + strings.Join(like, " AND ") + ")"}
	if !opts.IncludeArchived {
		conditions = append(conditions, "o.archived_at IS NULL")
	}
	if opts.Project != nil {
		args = append(args, *opts.Project)
		conditions = append(conditions, "o.project = ?")
	}
	if opts.Since > 0 {
		args = append(args, opts.Since)
		conditions = append(conditions, "o.created_at >= ?")
	}

	if opts.Room != nil {
		args = append(args, *opts.Room)
		conditions = append(conditions, "o.room = ?")
	}
	if opts.Agent != nil {
		args = append(args, *opts.Agent)
		conditions = append(conditions, "o.agent = ?")
	}
	if opts.TopicKey != nil {
		args = append(args, *opts.TopicKey)
		conditions = append(conditions, "o.topic_key = ?")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	args = append(args, limit)
	rankExpr := make([]string, 0, len(terms))
	for range terms {
		rankExpr = append(rankExpr, "CASE WHEN LOWER(o.title) LIKE ? OR LOWER(o.content) LIKE ? THEN 1 ELSE 0 END")
	}
	rankArgs := make([]any, 0, len(terms)*2)
	for _, term := range terms {
		rankArgs = append(rankArgs, "%"+term+"%", "%"+term+"%")
	}
	rows, err := s.db.Query(fmt.Sprintf(`SELECT o.*, (%s) AS _rank FROM observations o WHERE %s ORDER BY _rank DESC, o.created_at DESC LIMIT ?`,
		strings.Join(rankExpr, " + "), strings.Join(conditions, " AND ")), append(rankArgs, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.SearchResult{}
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sc pgObservationScanner
		var rank float64
		dest := sc.destinations(cols)
		for i, col := range cols {
			if col == "_rank" {
				dest[i] = &rank
			}
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		o := sc.observation()
		out = append(out, core.SearchResult{Obs: o, Score: rank, Excerpt: core.BuildExcerpt(o.Content, 150), Sources: []string{"like"}})
	}
	return out, rows.Err()
}

func (s *DuckDBStore) searchAll(opts core.SearchOpts) ([]core.SearchResult, error) {
	conditions := []string{"deleted_at IS NULL"}
	args := []any{}
	if !opts.IncludeArchived {
		conditions = append(conditions, "archived_at IS NULL")
	}
	if opts.Project != nil {
		args = append(args, *opts.Project)
		conditions = append(conditions, "project = ?")
	}
	if opts.Since > 0 {
		args = append(args, opts.Since)
		conditions = append(conditions, "created_at >= ?")
	}

	if opts.Room != nil {
		args = append(args, *opts.Room)
		conditions = append(conditions, "room = ?")
	}
	if opts.Agent != nil {
		args = append(args, *opts.Agent)
		conditions = append(conditions, "agent = ?")
	}
	if opts.TopicKey != nil {
		args = append(args, *opts.TopicKey)
		conditions = append(conditions, "topic_key = ?")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	args = append(args, limit)
	rows, err := s.db.Query(fmt.Sprintf("SELECT * FROM observations WHERE %s ORDER BY created_at DESC LIMIT ?", strings.Join(conditions, " AND ")), args...)
	if err != nil {
		return nil, err
	}
	observations, err := pgRowsObservations(rows)
	if err != nil {
		return nil, err
	}
	out := make([]core.SearchResult, 0, len(observations))
	for _, o := range observations {
		out = append(out, core.SearchResult{Obs: o, Score: 1, Excerpt: core.BuildExcerpt(o.Content, 150), Sources: []string{"fts5"}})
	}
	return out, nil
}

func (s *DuckDBStore) SaveSession(sess core.Session) error {
	_, err := s.db.Exec(`INSERT INTO sessions (id, project, agent, summary, goal, discoveries, accomplished,
		next_steps, files, started_at, ended_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		sess.ID, sess.Project, sess.Agent, sess.Summary, sess.Goal, sess.Discoveries,
		sess.Accomplished, sess.NextSteps, sess.Files, sess.StartedAt, sess.EndedAt)
	return err
}

func (s *DuckDBStore) UpdateSession(id string, patch map[string]any) error {
	query, args, err := ddPatch("sessions", "id", id, patch, true)
	if err != nil || query == "" {
		return err
	}
	_, err = s.db.Exec(query, args...)
	return err
}

func (s *DuckDBStore) GetSession(id string) (core.Session, bool, error) {
	rows, err := s.db.Query("SELECT * FROM sessions WHERE id = ?", id)
	if err != nil {
		return core.Session{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return core.Session{}, false, err
		}
		return core.Session{}, false, nil
	}
	sess, err := scanPGSession(rows)
	return sess, err == nil, err
}

func (s *DuckDBStore) TouchSession(id string, lastActivity int64) (bool, error) {
	var updated string
	err := s.db.QueryRow("UPDATE sessions SET last_activity = ? WHERE id = ? RETURNING id", lastActivity, id).Scan(&updated)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func (s *DuckDBStore) Context(project string, limit int64) ([]core.Observation, error) {
	rows, err := s.db.Query(`SELECT * FROM observations WHERE project = ? AND deleted_at IS NULL AND archived_at IS NULL ORDER BY created_at DESC LIMIT ?`, project, limit)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *DuckDBStore) Timeline(sessionID string) ([]core.Observation, error) {
	rows, err := s.db.Query("SELECT * FROM observations WHERE session_id = ? AND deleted_at IS NULL ORDER BY created_at ASC", sessionID)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *DuckDBStore) SaveRelation(r core.Relation) error {
	provenance, confidence := r.Provenance, r.Confidence
	if !r.ProvSet {
		provenance = core.ProvExtracted
	}
	if !r.ConfSet {
		confidence = r.Strength
	}
	_, err := s.db.Exec(`INSERT INTO relations (source_id, target_id, type, strength, evidence, created_at, provenance, confidence, extractor)
		VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT (source_id,target_id,type) DO UPDATE SET
		strength=EXCLUDED.strength, evidence=EXCLUDED.evidence, provenance=EXCLUDED.provenance,
		confidence=EXCLUDED.confidence, extractor=EXCLUDED.extractor`, r.SourceID, r.TargetID, r.Type,
		r.Strength, r.Evidence, r.CreatedAt, provenance, confidence, r.Extractor)
	return err
}

func (s *DuckDBStore) GetRelations(obsID string) ([]core.Relation, error) {
	rows, err := s.db.Query("SELECT * FROM relations WHERE source_id = ? OR target_id = ? ORDER BY strength DESC", obsID, obsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Relation{}
	for rows.Next() {
		r, err := pgRelation(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *DuckDBStore) UpdateRelationStrength(sourceID, targetID string, strength float64) error {
	_, err := s.db.Exec("UPDATE relations SET strength = ? WHERE source_id = ? AND target_id = ?", strength, sourceID, targetID)
	return err
}

func (s *DuckDBStore) FindRelation(sourceID, targetID, typ string) (core.Relation, bool, error) {
	r, err := pgRelation(s.db.QueryRow("SELECT * FROM relations WHERE source_id = ? AND target_id = ? AND type = ? LIMIT 1", sourceID, targetID, typ).Scan)
	if err == sql.ErrNoRows {
		return core.Relation{}, false, nil
	}
	return r, err == nil, err
}

func (s *DuckDBStore) DeleteRelation(sourceID, targetID, typ string) error {
	_, err := s.db.Exec("DELETE FROM relations WHERE source_id = ? AND target_id = ? AND type = ?", sourceID, targetID, typ)
	return err
}

func (s *DuckDBStore) FindRelationsBetween(sourceID, targetID string) ([]core.Relation, error) {
	rows, err := s.db.Query("SELECT * FROM relations WHERE (source_id = ? AND target_id = ?) OR (source_id = ? AND target_id = ?)", sourceID, targetID, sourceID, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Relation{}
	for rows.Next() {
		r, err := pgRelation(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *DuckDBStore) UpdateDecay(id string, strength float64, accessCount, lastAccessed int64) error {
	_, err := s.db.Exec("UPDATE observations SET strength=?, access_count=?, last_accessed=?, updated_at=? WHERE id=?", strength, accessCount, lastAccessed, pgNow(), id)
	return err
}

func (s *DuckDBStore) Archive(id string) error {
	_, err := s.db.Exec("UPDATE observations SET archived_at=? WHERE id=?", pgNow(), id)
	return err
}

func (s *DuckDBStore) GetWeak(threshold float64) ([]core.Observation, error) {
	rows, err := s.db.Query(`SELECT o.* FROM observations o INNER JOIN archivable_observations a ON o.id = a.id WHERE o.strength < ? LIMIT 500`, threshold)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *DuckDBStore) Reinforce(id string) error {
	now := pgNow()
	_, err := s.db.Exec(`UPDATE observations SET access_count=access_count+1, last_accessed=?, strength=LEAST(1.0,strength+0.05), updated_at=? WHERE id=?`, now, id)
	return err
}

func (s *DuckDBStore) FindByHash(hash, project string, since int64) (core.Observation, bool, error) {
	return s.queryObservation("SELECT * FROM observations WHERE content_hash=? AND project=? AND created_at>? AND deleted_at IS NULL LIMIT 1", hash, project, since)
}

func (s *DuckDBStore) FindByTopicKey(topicKey, project, scope string) (core.Observation, bool, error) {
	if topicKey == "" {
		return core.Observation{}, false, nil
	}
	return s.queryObservation("SELECT * FROM observations WHERE topic_key=? AND project=? AND scope=? AND deleted_at IS NULL LIMIT 1", topicKey, project, scope)
}

func (s *DuckDBStore) Stats(project *string) (core.StoreStats, error) {
	where, args := "WHERE deleted_at IS NULL", []any{}
	if project != nil {
		where, args = "WHERE project=? AND deleted_at IS NULL", []any{*project}
	}
	var result core.StoreStats
	if err := s.db.QueryRow("SELECT COUNT(*) FROM observations "+where, args...).Scan(&result.TotalObservations); err != nil {
		return result, err
	}
	result.ByType, result.ByProject = map[string]int64{}, map[string]int64{}
	for _, target := range []struct {
		query string
		dest  map[string]int64
	}{
		{"SELECT type, COUNT(*) FROM observations " + where + " GROUP BY type", result.ByType},
		{"SELECT project, COUNT(*) FROM observations " + where + " GROUP BY project", result.ByProject},
	} {
		rows, err := s.db.Query(target.query, args...)
		if err != nil {
			return result, err
		}
		for rows.Next() {
			var key string
			var count int64
			if err := rows.Scan(&key, &count); err != nil {
				rows.Close()
				return result, err
			}
			target.dest[key] = count
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return result, err
		}
		rows.Close()
	}
	var avg sql.NullFloat64
	if err := s.db.QueryRow("SELECT AVG(strength) FROM observations "+where, args...).Scan(&avg); err != nil {
		return result, err
	}
	if avg.Valid {
		result.AvgStrength = avg.Float64
	}
	if err := s.db.QueryRow("SELECT COUNT(*) FROM observations WHERE archived_at IS NOT NULL AND deleted_at IS NULL").Scan(&result.Archived); err != nil {
		return result, err
	}
	if err := s.db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&result.TotalSessions); err != nil {
		return result, err
	}
	if err := s.db.QueryRow("SELECT COUNT(*) FROM relations").Scan(&result.TotalRelations); err != nil {
		return result, err
	}
	return result, nil
}

func (s *DuckDBStore) LogSearch(query, project string, resultTypes []string) error {
	typesJSON, err := json.Marshal(resultTypes)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO search_log (id,query,project,result_types,result_count,created_at) VALUES (?,?,?,?,?,?)", randomID36(), query, project, string(typesJSON), len(resultTypes), pgNow())
	return err
}

func (s *DuckDBStore) GetPreferences(project string, since int64) ([]core.PreferencePattern, error) {
	rows, err := s.db.Query(`SELECT result_types, COUNT(*) FROM search_log WHERE project=? AND created_at>? GROUP BY result_types ORDER BY COUNT(*) DESC LIMIT 20`, project, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.PreferencePattern{}
	for rows.Next() {
		var encoded string
		var count int64
		if err := rows.Scan(&encoded, &count); err != nil {
			return nil, err
		}
		var types []string
		if err := json.Unmarshal([]byte(encoded), &types); err != nil {
			return nil, err
		}
		kind := "discovery"
		if len(types) > 0 {
			kind = types[0]
		}
		out = append(out, core.PreferencePattern{ObsType: kind, TopicFamily: strings.Join(types, ","), AccessCount: count})
	}
	return out, rows.Err()
}

func (s *DuckDBStore) SaveBelief(b core.Belief) error {
	evidence, err := json.Marshal(b.EvidenceIDs)
	if err != nil {
		return err
	}
	contradicted, err := json.Marshal(b.ContradictedBy)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO beliefs (id,project,statement,confidence,evidence_ids,contradicted_by,pinned,created_at,updated_at,deleted_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, b.ID, b.Project, b.Statement, b.Confidence,
		string(evidence), string(contradicted), b.Pinned, b.CreatedAt, b.UpdatedAt, b.DeletedAt)
	return err
}

func (s *DuckDBStore) UpdateBelief(id string, patch map[string]any) error {
	encoded := make(map[string]any, len(patch))
	for key, value := range patch {
		if values, ok := value.([]string); ok {
			b, err := json.Marshal(values)
			if err != nil {
				return err
			}
			value = string(b)
		}
		encoded[key] = value
	}
	query, args, err := ddPatch("beliefs", "id", id, encoded, true)
	if err != nil || query == "" {
		return err
	}
	_, err = s.db.Exec(query, args...)
	return err
}

func (s *DuckDBStore) GetBelief(id string) (core.Belief, bool, error) {
	b, err := scanPGBelief(s.db.QueryRow("SELECT id,project,statement,confidence,evidence_ids,contradicted_by,pinned,created_at,updated_at,deleted_at FROM beliefs WHERE id=?", id).Scan)
	if err == sql.ErrNoRows {
		return core.Belief{}, false, nil
	}
	return b, err == nil, err
}

func (s *DuckDBStore) ListBeliefs(project string, minConfidence float64) ([]core.Belief, error) {
	rows, err := s.db.Query("SELECT id,project,statement,confidence,evidence_ids,contradicted_by,pinned,created_at,updated_at,deleted_at FROM beliefs WHERE project=? AND confidence >= ? AND deleted_at IS NULL ORDER BY confidence DESC", project, minConfidence)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Belief{}
	for rows.Next() {
		b, err := scanPGBelief(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *DuckDBStore) DeleteBelief(id string) error {
	_, err := s.db.Exec("UPDATE beliefs SET deleted_at=? WHERE id=?", pgNow(), id)
	return err
}

func (s *DuckDBStore) GetObsByRoom(room, project string, limit int64) ([]core.Observation, error) {
	rows, err := s.db.Query("SELECT * FROM observations WHERE room=? AND project=? AND deleted_at IS NULL AND archived_at IS NULL ORDER BY created_at DESC LIMIT ?", room, project, limit)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *DuckDBStore) MarkSuperseded(obsID, beliefID string) error {
	_, err := s.db.Exec("UPDATE observations SET superseded_by=? WHERE id=?", beliefID, obsID)
	return err
}

func (s *DuckDBStore) GetByTimeRange(project string, from, to int64) ([]core.Observation, error) {
	rows, err := s.db.Query("SELECT * FROM observations WHERE project=? AND created_at >= ? AND created_at <= ? AND deleted_at IS NULL ORDER BY created_at ASC", project, from, to)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *DuckDBStore) ExecRaw(query string, args ...any) error {
	_, err := s.db.Exec(query, args...)
	return err
}
