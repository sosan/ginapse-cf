// Package store — PostgreSQL adapter for the core Store port (the Go
// counterpart of src/adapters/self-hosted/PostgresStore.ts).
//
// The schema is provisioned outside the binary, like TS. Apply the single
// consolidated, idempotent file (safe on fresh installs and existing ones):
//
//	psql -v ON_ERROR_STOP=1 -1 $DATABASE_URL -f migrations/other-engines/postgres.sql
package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"ginapse-go/internal/core"
)

// PostgresStore implements core.Store using PostgreSQL and pgx.
type PostgresStore struct {
	db *sql.DB
}

var _ core.Store = (*PostgresStore)(nil)

// OpenPostgres opens and verifies a PostgreSQL connection using a pgx URL or
// connection string. The database must already have the Ginapse migrations.
func OpenPostgres(databaseURL string) (*PostgresStore, error) {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &PostgresStore{db: db}, nil
}

// Close releases the connection pool.
func (s *PostgresStore) Close() error { return s.db.Close() }

func pgNow() int64 { return time.Now().UnixMilli() }

// pgObservationScanner maps by column name so SELECT * tolerates generated and
// migration-added columns without exposing them in the core JSON contract.
type pgObservationScanner struct {
	o                                                                                  core.Observation
	verbatim, topicKey, room, agent, promptContext, supersededBy, mergedFrom, parentID sql.NullString
	archivedAt, lastSeenAt, deletedAt                                                  sql.NullInt64
	saliency, projectCentrality                                                        sql.NullFloat64
	relationDegree, contradictionCount, evidenceCount                                  sql.NullInt64
	pinned                                                                             sql.NullBool
}

func (sc *pgObservationScanner) destinations(cols []string) []any {
	known := map[string]any{
		"id": &sc.o.ID, "title": &sc.o.Title, "type": &sc.o.Type, "content": &sc.o.Content,
		"verbatim": &sc.verbatim, "topic_key": &sc.topicKey, "scope": &sc.o.Scope,
		"project": &sc.o.Project, "room": &sc.room, "session_id": &sc.o.SessionID,
		"agent": &sc.agent, "prompt_context": &sc.promptContext, "privacy": &sc.o.Privacy,
		"content_hash": &sc.o.ContentHash, "strength": &sc.o.Strength,
		"access_count": &sc.o.AccessCount, "last_accessed": &sc.o.LastAccessed,
		"archived_at": &sc.archivedAt, "superseded_by": &sc.supersededBy,
		"parent_id":       &sc.parentID,
		"duplicate_count": &sc.o.DuplicateCnt, "revision_count": &sc.o.RevisionCnt,
		"last_seen_at": &sc.lastSeenAt, "deleted_at": &sc.deletedAt,
		"created_at": &sc.o.CreatedAt, "updated_at": &sc.o.UpdatedAt,
		"pinned": &sc.pinned, "saliency": &sc.saliency,
		"relation_degree": &sc.relationDegree, "contradiction_count": &sc.contradictionCount,
		"project_centrality": &sc.projectCentrality, "evidence_count": &sc.evidenceCount,
		"merged_from": &sc.mergedFrom,
	}
	dest := make([]any, len(cols))
	for i, col := range cols {
		if d, ok := known[col]; ok {
			dest[i] = d
		} else {
			var ignored any
			dest[i] = &ignored
		}
	}
	return dest
}

func (sc *pgObservationScanner) observation() core.Observation {
	sc.o.Verbatim = nullStr(sc.verbatim)
	sc.o.TopicKey = nullStr(sc.topicKey)
	sc.o.Room = nullStr(sc.room)
	sc.o.Agent = nullStr(sc.agent)
	sc.o.PromptContext = nullStr(sc.promptContext)
	sc.o.SupersededBy = nullStr(sc.supersededBy)
	sc.o.ParentID = nullStr(sc.parentID)
	if sc.archivedAt.Valid {
		sc.o.ArchivedAt = &sc.archivedAt.Int64
	}
	if sc.lastSeenAt.Valid {
		sc.o.LastSeenAt = &sc.lastSeenAt.Int64
	}
	if sc.deletedAt.Valid {
		sc.o.DeletedAt = &sc.deletedAt.Int64
	}
	sc.o.Pinned = sc.pinned.Valid && sc.pinned.Bool
	if sc.saliency.Valid {
		sc.o.Saliency = sc.saliency.Float64
	}
	if sc.relationDegree.Valid {
		sc.o.RelationDegree = sc.relationDegree.Int64
	}
	if sc.contradictionCount.Valid {
		sc.o.ContradictionCount = sc.contradictionCount.Int64
	}
	if sc.projectCentrality.Valid {
		sc.o.ProjectCentrality = sc.projectCentrality.Float64
	}
	if sc.evidenceCount.Valid {
		sc.o.EvidenceCount = sc.evidenceCount.Int64
	}
	return sc.o
}

func scanPGObservation(rows *sql.Rows) (core.Observation, error) {
	cols, err := rows.Columns()
	if err != nil {
		return core.Observation{}, err
	}
	var sc pgObservationScanner
	if err := rows.Scan(sc.destinations(cols)...); err != nil {
		return core.Observation{}, err
	}
	return sc.observation(), nil
}

func (s *PostgresStore) queryObservation(query string, args ...any) (core.Observation, bool, error) {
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

func pgRowsObservations(rows *sql.Rows) ([]core.Observation, error) {
	defer rows.Close()
	out := []core.Observation{}
	for rows.Next() {
		o, err := scanPGObservation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func pgPatch(table, idColumn, id string, patch map[string]any, omitID bool) (string, []any, error) {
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
	args = append(args, id)
	for i, key := range keys {
		sets = append(sets, fmt.Sprintf("%s = $%d", key, i+2))
		args = append(args, patch[key])
	}
	return fmt.Sprintf("UPDATE %s SET %s WHERE %s = $1", table, strings.Join(sets, ", "), idColumn), args, nil
}

func validPGIdentifier(value string) bool {
	if value == "" {
		return false
	}
	first := value[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || first == '_') {
		return false
	}
	for i := 1; i < len(value); i++ {
		b := value[i]
		if !((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_') {
			return false
		}
	}
	return true
}

// pgEmptyAsNull — ” must become NULL for topic_key (see Save): the unique
// index idx_topic_key counts ” as a value while NULLs never collide, and
// ClickHouse stores ” by default, so a CH->PG sync would hit duplicate key.
func pgEmptyAsNull(s *string) any {
	if s == nil || *s == "" {
		return nil
	}
	return *s
}

func (s *PostgresStore) Save(o core.Observation) (core.SaveResult, error) {
	_, err := s.db.Exec(`INSERT INTO observations (
		id, title, type, content, verbatim, topic_key, scope, project, room, session_id,
		agent, prompt_context, privacy, content_hash, strength, access_count, last_accessed,
		archived_at, saliency, pinned, relation_degree, contradiction_count, project_centrality,
		evidence_count, merged_from, duplicate_count, revision_count, last_seen_at, deleted_at,
		created_at, updated_at, parent_id
	) VALUES (
		$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,
		$25,$26,$27,$28,$29,$30,$31,$32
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

func (s *PostgresStore) Update(id string, patch map[string]any) error {
	query, args, err := pgPatch("observations", "id", id, patch, true)
	if err != nil || query == "" {
		return err
	}
	_, err = s.db.Exec(query, args...)
	return err
}

func (s *PostgresStore) Delete(id string, hard bool) error {
	if hard {
		_, err := s.db.Exec("DELETE FROM observations WHERE id = $1", id)
		return err
	}
	_, err := s.db.Exec("UPDATE observations SET deleted_at = $1 WHERE id = $2", pgNow(), id)
	return err
}

func (s *PostgresStore) GetByID(id string) (core.Observation, bool, error) {
	return s.queryObservation("SELECT * FROM observations WHERE id = $1", id)
}

func (s *PostgresStore) GetAll(project string, limit int64) ([]core.Observation, error) {
	if project != "" {
		rows, err := s.db.Query("SELECT * FROM observations WHERE project = $1 AND deleted_at IS NULL LIMIT $2", project, limit)
		if err != nil {
			return nil, err
		}
		return pgRowsObservations(rows)
	}
	rows, err := s.db.Query("SELECT * FROM observations WHERE deleted_at IS NULL LIMIT $1", limit)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *PostgresStore) Search(query string, opts core.SearchOpts) ([]core.SearchResult, error) {
	if query == "*" {
		return s.searchAll(opts)
	}
	conditions := []string{"o.deleted_at IS NULL", "o.search_vec @@ websearch_to_tsquery('ginapse', $1)"}
	args := []any{query}
	if !opts.IncludeArchived {
		conditions = append(conditions, "o.archived_at IS NULL")
	}
	if opts.Project != nil {
		args = append(args, *opts.Project)
		conditions = append(conditions, fmt.Sprintf("o.project = $%d", len(args)))
	}
	if opts.Since > 0 {
		args = append(args, opts.Since)
		conditions = append(conditions, fmt.Sprintf("o.created_at >= $%d", len(args)))
	}

	if opts.Room != nil {
		args = append(args, *opts.Room)
		conditions = append(conditions, fmt.Sprintf("o.room = $%d", len(args)))
	}
	if opts.Agent != nil {
		args = append(args, *opts.Agent)
		conditions = append(conditions, fmt.Sprintf("o.agent = $%d", len(args)))
	}
	if opts.TopicKey != nil {
		args = append(args, *opts.TopicKey)
		conditions = append(conditions, fmt.Sprintf("o.topic_key = $%d", len(args)))
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	args = append(args, limit)
	rows, err := s.db.Query(fmt.Sprintf(`SELECT o.*, ts_rank(o.search_vec, websearch_to_tsquery('ginapse', $1))::double precision AS _rank
		FROM observations o WHERE %s ORDER BY _rank DESC LIMIT $%d`, strings.Join(conditions, " AND "), len(args)), args...)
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
		out = append(out, core.SearchResult{Obs: o, Score: rank, Excerpt: core.BuildExcerpt(o.Content, 150), Sources: []string{"fts5"}})
	}
	return out, rows.Err()
}

func (s *PostgresStore) searchAll(opts core.SearchOpts) ([]core.SearchResult, error) {
	conditions := []string{"deleted_at IS NULL"}
	args := []any{}
	if !opts.IncludeArchived {
		conditions = append(conditions, "archived_at IS NULL")
	}
	if opts.Project != nil {
		args = append(args, *opts.Project)
		conditions = append(conditions, fmt.Sprintf("project = $%d", len(args)))
	}
	if opts.Since > 0 {
		args = append(args, opts.Since)
		conditions = append(conditions, fmt.Sprintf("created_at >= $%d", len(args)))
	}

	if opts.Room != nil {
		args = append(args, *opts.Room)
		conditions = append(conditions, fmt.Sprintf("room = $%d", len(args)))
	}
	if opts.Agent != nil {
		args = append(args, *opts.Agent)
		conditions = append(conditions, fmt.Sprintf("agent = $%d", len(args)))
	}
	if opts.TopicKey != nil {
		args = append(args, *opts.TopicKey)
		conditions = append(conditions, fmt.Sprintf("topic_key = $%d", len(args)))
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	args = append(args, limit)
	rows, err := s.db.Query(fmt.Sprintf("SELECT * FROM observations WHERE %s ORDER BY created_at DESC LIMIT $%d", strings.Join(conditions, " AND "), len(args)), args...)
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

func (s *PostgresStore) SaveSession(sess core.Session) error {
	_, err := s.db.Exec(`INSERT INTO sessions (id, project, agent, summary, goal, discoveries, accomplished,
		next_steps, files, started_at, ended_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		sess.ID, sess.Project, sess.Agent, sess.Summary, sess.Goal, sess.Discoveries,
		sess.Accomplished, sess.NextSteps, sess.Files, sess.StartedAt, sess.EndedAt)
	return err
}

func (s *PostgresStore) UpdateSession(id string, patch map[string]any) error {
	query, args, err := pgPatch("sessions", "id", id, patch, true)
	if err != nil || query == "" {
		return err
	}
	_, err = s.db.Exec(query, args...)
	return err
}

func scanPGSession(rows *sql.Rows) (core.Session, error) {
	cols, err := rows.Columns()
	if err != nil {
		return core.Session{}, err
	}
	var sess core.Session
	var agent, summary, goal, discoveries, accomplished, nextSteps, files, beliefsFormed, episodeID sql.NullString
	var endedAt sql.NullInt64
	known := map[string]any{
		"id": &sess.ID, "project": &sess.Project, "agent": &agent, "summary": &summary,
		"goal": &goal, "discoveries": &discoveries, "accomplished": &accomplished,
		"next_steps": &nextSteps, "files": &files, "started_at": &sess.StartedAt,
		"ended_at": &endedAt, "beliefs_formed": &beliefsFormed, "episode_id": &episodeID,
	}
	dest := make([]any, len(cols))
	for i, col := range cols {
		if value, ok := known[col]; ok {
			dest[i] = value
		} else {
			var ignored any
			dest[i] = &ignored
		}
	}
	if err := rows.Scan(dest...); err != nil {
		return core.Session{}, err
	}
	sess.Agent, sess.Summary, sess.Goal = nullStr(agent), nullStr(summary), nullStr(goal)
	sess.Discoveries, sess.Accomplished = nullStr(discoveries), nullStr(accomplished)
	sess.NextSteps, sess.Files, sess.EpisodeID = nullStr(nextSteps), nullStr(files), nullStr(episodeID)
	sess.BeliefsFormed = beliefsFormed.String
	if endedAt.Valid {
		sess.EndedAt = &endedAt.Int64
	}
	return sess, nil
}

func (s *PostgresStore) GetSession(id string) (core.Session, bool, error) {
	rows, err := s.db.Query("SELECT * FROM sessions WHERE id = $1", id)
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

func (s *PostgresStore) TouchSession(id string, lastActivity int64) (bool, error) {
	var updated string
	err := s.db.QueryRow("UPDATE sessions SET last_activity = $1 WHERE id = $2 RETURNING id", lastActivity, id).Scan(&updated)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func (s *PostgresStore) Context(project string, limit int64) ([]core.Observation, error) {
	rows, err := s.db.Query(`SELECT * FROM observations WHERE project = $1 AND deleted_at IS NULL AND archived_at IS NULL ORDER BY created_at DESC LIMIT $2`, project, limit)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *PostgresStore) Timeline(sessionID string) ([]core.Observation, error) {
	rows, err := s.db.Query("SELECT * FROM observations WHERE session_id = $1 AND deleted_at IS NULL ORDER BY created_at ASC", sessionID)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func pgRelation(scan func(...any) error) (core.Relation, error) {
	var r core.Relation
	var extractor sql.NullString
	err := scan(&r.SourceID, &r.TargetID, &r.Type, &r.Strength, &r.Evidence, &r.CreatedAt, &r.Provenance, &r.Confidence, &extractor)
	if err == nil {
		r.Extractor = nullStr(extractor)
		r.ProvSet = true
		r.ConfSet = true
	}
	return r, err
}

func (s *PostgresStore) SaveRelation(r core.Relation) error {
	provenance, confidence := r.Provenance, r.Confidence
	if !r.ProvSet {
		provenance = core.ProvExtracted
	}
	if !r.ConfSet {
		confidence = r.Strength
	}
	_, err := s.db.Exec(`INSERT INTO relations (source_id, target_id, type, strength, evidence, created_at, provenance, confidence, extractor)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT (source_id,target_id,type) DO UPDATE SET
		strength=EXCLUDED.strength, evidence=EXCLUDED.evidence, provenance=EXCLUDED.provenance,
		confidence=EXCLUDED.confidence, extractor=EXCLUDED.extractor`, r.SourceID, r.TargetID, r.Type,
		r.Strength, r.Evidence, r.CreatedAt, provenance, confidence, r.Extractor)
	return err
}

func (s *PostgresStore) GetRelations(obsID string) ([]core.Relation, error) {
	rows, err := s.db.Query("SELECT * FROM relations WHERE source_id = $1 OR target_id = $1 ORDER BY strength DESC", obsID)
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

func (s *PostgresStore) UpdateRelationStrength(sourceID, targetID string, strength float64) error {
	_, err := s.db.Exec("UPDATE relations SET strength = $1 WHERE source_id = $2 AND target_id = $3", strength, sourceID, targetID)
	return err
}

func (s *PostgresStore) FindRelation(sourceID, targetID, typ string) (core.Relation, bool, error) {
	r, err := pgRelation(s.db.QueryRow("SELECT * FROM relations WHERE source_id = $1 AND target_id = $2 AND type = $3 LIMIT 1", sourceID, targetID, typ).Scan)
	if err == sql.ErrNoRows {
		return core.Relation{}, false, nil
	}
	return r, err == nil, err
}

func (s *PostgresStore) DeleteRelation(sourceID, targetID, typ string) error {
	_, err := s.db.Exec("DELETE FROM relations WHERE source_id = $1 AND target_id = $2 AND type = $3", sourceID, targetID, typ)
	return err
}

func (s *PostgresStore) FindRelationsBetween(sourceID, targetID string) ([]core.Relation, error) {
	rows, err := s.db.Query("SELECT * FROM relations WHERE (source_id = $1 AND target_id = $2) OR (source_id = $2 AND target_id = $1)", sourceID, targetID)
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

func (s *PostgresStore) UpdateDecay(id string, strength float64, accessCount, lastAccessed int64) error {
	_, err := s.db.Exec("UPDATE observations SET strength=$1, access_count=$2, last_accessed=$3, updated_at=$4 WHERE id=$5", strength, accessCount, lastAccessed, pgNow(), id)
	return err
}

func (s *PostgresStore) Archive(id string) error {
	_, err := s.db.Exec("UPDATE observations SET archived_at=$1 WHERE id=$2", pgNow(), id)
	return err
}

func (s *PostgresStore) GetWeak(threshold float64) ([]core.Observation, error) {
	rows, err := s.db.Query(`SELECT o.* FROM observations o INNER JOIN archivable_observations a ON o.id = a.id WHERE o.strength < $1 LIMIT 500`, threshold)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *PostgresStore) Reinforce(id string) error {
	now := pgNow()
	_, err := s.db.Exec(`UPDATE observations SET access_count=access_count+1, last_accessed=$1, strength=LEAST(1.0,strength+0.05), updated_at=$1 WHERE id=$2`, now, id)
	return err
}

func (s *PostgresStore) FindByHash(hash, project string, since int64) (core.Observation, bool, error) {
	return s.queryObservation("SELECT * FROM observations WHERE content_hash=$1 AND project=$2 AND created_at>$3 AND deleted_at IS NULL LIMIT 1", hash, project, since)
}

func (s *PostgresStore) FindByTopicKey(topicKey, project, scope string) (core.Observation, bool, error) {
	if topicKey == "" {
		return core.Observation{}, false, nil
	}
	return s.queryObservation("SELECT * FROM observations WHERE topic_key=$1 AND project=$2 AND scope=$3 AND deleted_at IS NULL LIMIT 1", topicKey, project, scope)
}

func (s *PostgresStore) Stats(project *string) (core.StoreStats, error) {
	where, args := "WHERE deleted_at IS NULL", []any{}
	if project != nil {
		where, args = "WHERE project=$1 AND deleted_at IS NULL", []any{*project}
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

func (s *PostgresStore) LogSearch(query, project string, resultTypes []string) error {
	typesJSON, err := json.Marshal(resultTypes)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO search_log (id,query,project,result_types,result_count,created_at) VALUES ($1,$2,$3,$4::jsonb,$5,$6)", randomID36(), query, project, string(typesJSON), len(resultTypes), pgNow())
	return err
}

func (s *PostgresStore) GetPreferences(project string, since int64) ([]core.PreferencePattern, error) {
	rows, err := s.db.Query(`SELECT result_types::text, COUNT(*) FROM search_log WHERE project=$1 AND created_at>$2 GROUP BY result_types ORDER BY COUNT(*) DESC LIMIT 20`, project, since)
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

func (s *PostgresStore) SaveBelief(b core.Belief) error {
	evidence, err := json.Marshal(b.EvidenceIDs)
	if err != nil {
		return err
	}
	contradicted, err := json.Marshal(b.ContradictedBy)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO beliefs (id,project,statement,confidence,evidence_ids,contradicted_by,pinned,created_at,updated_at,deleted_at)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7,$8,$9,$10)`, b.ID, b.Project, b.Statement, b.Confidence,
		string(evidence), string(contradicted), b.Pinned, b.CreatedAt, b.UpdatedAt, b.DeletedAt)
	return err
}

func (s *PostgresStore) UpdateBelief(id string, patch map[string]any) error {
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
	query, args, err := pgPatch("beliefs", "id", id, encoded, true)
	if err != nil || query == "" {
		return err
	}
	for i, key := range sortedPatchKeys(encoded, true, "id") {
		if key == "evidence_ids" || key == "contradicted_by" {
			query = strings.Replace(query, fmt.Sprintf("$%d", i+2), fmt.Sprintf("$%d::jsonb", i+2), 1)
		}
	}
	_, err = s.db.Exec(query, args...)
	return err
}

func sortedPatchKeys(patch map[string]any, omitID bool, idColumn string) []string {
	keys := make([]string, 0, len(patch))
	for key := range patch {
		if omitID && key == idColumn {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func scanPGBelief(scan func(...any) error) (core.Belief, error) {
	var b core.Belief
	var evidence, contradicted string
	var deletedAt sql.NullInt64
	err := scan(&b.ID, &b.Project, &b.Statement, &b.Confidence, &evidence, &contradicted, &b.Pinned, &b.CreatedAt, &b.UpdatedAt, &deletedAt)
	if err != nil {
		return b, err
	}
	b.EvidenceIDs, b.ContradictedBy = []string{}, []string{}
	if err := json.Unmarshal([]byte(evidence), &b.EvidenceIDs); err != nil {
		return b, err
	}
	if err := json.Unmarshal([]byte(contradicted), &b.ContradictedBy); err != nil {
		return b, err
	}
	if deletedAt.Valid {
		b.DeletedAt = &deletedAt.Int64
	}
	return b, nil
}

func (s *PostgresStore) GetBelief(id string) (core.Belief, bool, error) {
	b, err := scanPGBelief(s.db.QueryRow("SELECT id,project,statement,confidence,evidence_ids::text,contradicted_by::text,pinned,created_at,updated_at,deleted_at FROM beliefs WHERE id=$1", id).Scan)
	if err == sql.ErrNoRows {
		return core.Belief{}, false, nil
	}
	return b, err == nil, err
}

func (s *PostgresStore) ListBeliefs(project string, minConfidence float64) ([]core.Belief, error) {
	rows, err := s.db.Query("SELECT id,project,statement,confidence,evidence_ids::text,contradicted_by::text,pinned,created_at,updated_at,deleted_at FROM beliefs WHERE project=$1 AND confidence >= $2 AND deleted_at IS NULL ORDER BY confidence DESC", project, minConfidence)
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

func (s *PostgresStore) DeleteBelief(id string) error {
	_, err := s.db.Exec("UPDATE beliefs SET deleted_at=$1 WHERE id=$2", pgNow(), id)
	return err
}

func (s *PostgresStore) GetObsByRoom(room, project string, limit int64) ([]core.Observation, error) {
	rows, err := s.db.Query("SELECT * FROM observations WHERE room=$1 AND project=$2 AND deleted_at IS NULL AND archived_at IS NULL ORDER BY created_at DESC LIMIT $3", room, project, limit)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *PostgresStore) MarkSuperseded(obsID, beliefID string) error {
	_, err := s.db.Exec("UPDATE observations SET superseded_by=$1 WHERE id=$2", beliefID, obsID)
	return err
}

func (s *PostgresStore) GetByTimeRange(project string, from, to int64) ([]core.Observation, error) {
	rows, err := s.db.Query("SELECT * FROM observations WHERE project=$1 AND created_at >= $2 AND created_at <= $3 AND deleted_at IS NULL ORDER BY created_at ASC", project, from, to)
	if err != nil {
		return nil, err
	}
	return pgRowsObservations(rows)
}

func (s *PostgresStore) ExecRaw(query string, args ...any) error {
	_, err := s.db.Exec(query, args...)
	return err
}
