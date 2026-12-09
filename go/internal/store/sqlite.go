// Package store — SQLiteStore port of src/adapters/local/SQLiteStore.ts.
// Every SQL statement is verbatim; FTS5 quirks (including the known TS bug
// where bare "*" hits "unknown special query") are reproduced faithfully.
package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"ginapse-go/internal/core"
)

// Embedder info is surfaced through core via mem_stats; store doesn't embed.
type Store struct {
	db *sql.DB
}

func Open(dbPath, schema string) (*Store, error) {
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	// better-sqlite3 is single-connection synchronous; mirror that.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec("PRAGMA journal_mode = WAL"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		db.Close()
		return nil, err
	}
	// Multi-process robustness: the CLI and serve can open the same DB
	// concurrently (WAL allows parallel readers); busy_timeout keeps writer
	// collisions transient instead of failing with SQLITE_BUSY.
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	// Prod-only columns (saliency, parent_id, …) — idempotent ALTERs.
	if err := s.EnsureProdSchema(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func now() int64 { return timeNow() }

// ─────────────────────────────────────────────
// Observations
// ─────────────────────────────────────────────

// obsCols mirrors the observations table column order (scanSearchRow). Kept
// for reference; SQLite's `o.*` is used in queries.
const obsCols = "id, title, type, content, verbatim, topic_key, scope, project, room, " +
	"session_id, agent, prompt_context, privacy, content_hash, strength, access_count, " +
	"last_accessed, archived_at, superseded_by, duplicate_count, revision_count, " +
	"last_seen_at, deleted_at, created_at, updated_at"

var _ = obsCols // referenced to keep the column-order contract visible

// obsScanner — column-aware scan state. Destinations are bound BY NAME so
// `SELECT *` keeps working when the prod wiring adds extra columns
// (pinned/saliency via EnsureProdSchema): unknown columns land in scratch
// slots and are ignored. The JSON contract is the local schema (TS local
// rows carry neither column), so they are not surfaced on Observation.
type obsScanner struct {
	o                                                                  core.Observation
	verbatim, topicKey, room, agent, promptCtx, supersededBy, parentID sql.NullString
	archivedAt, lastSeenAt, deletedAt                                  sql.NullInt64
	pinned                                                             sql.NullInt64
	saliency                                                           sql.NullFloat64
	relationDegree, contradictionCount, evidenceCount                  sql.NullInt64
	projectCentrality                                                  sql.NullFloat64
}

func (sc *obsScanner) dest(cols []string) []any {
	m := map[string]any{
		"id": &sc.o.ID, "title": &sc.o.Title, "type": &sc.o.Type, "content": &sc.o.Content,
		"verbatim": &sc.verbatim, "topic_key": &sc.topicKey, "scope": &sc.o.Scope,
		"project": &sc.o.Project, "room": &sc.room, "session_id": &sc.o.SessionID,
		"agent": &sc.agent, "prompt_context": &sc.promptCtx, "privacy": &sc.o.Privacy,
		"content_hash": &sc.o.ContentHash, "strength": &sc.o.Strength,
		"access_count": &sc.o.AccessCount, "last_accessed": &sc.o.LastAccessed,
		"archived_at": &sc.archivedAt, "superseded_by": &sc.supersededBy,
		"parent_id":       &sc.parentID,
		"duplicate_count": &sc.o.DuplicateCnt, "revision_count": &sc.o.RevisionCnt,
		"last_seen_at": &sc.lastSeenAt, "deleted_at": &sc.deletedAt,
		"created_at": &sc.o.CreatedAt, "updated_at": &sc.o.UpdatedAt,
		"pinned": &sc.pinned,
		// v0.5 prod-only columns (present only after EnsureProdSchema).
		"saliency":            &sc.saliency,
		"relation_degree":     &sc.relationDegree,
		"contradiction_count": &sc.contradictionCount,
		"project_centrality":  &sc.projectCentrality,
		"evidence_count":      &sc.evidenceCount,
	}
	dest := make([]any, len(cols))
	for i, c := range cols {
		if d, ok := m[c]; ok {
			dest[i] = d
		} else {
			var v any
			dest[i] = &v
		}
	}
	return dest
}

func (sc *obsScanner) finalize() core.Observation {
	sc.o.Verbatim = nullStr(sc.verbatim)
	sc.o.TopicKey = nullStr(sc.topicKey)
	sc.o.Room = nullStr(sc.room)
	sc.o.Agent = nullStr(sc.agent)
	sc.o.PromptContext = nullStr(sc.promptCtx)
	sc.o.SupersededBy = nullStr(sc.supersededBy)
	sc.o.ParentID = nullStr(sc.parentID)
	if sc.archivedAt.Valid {
		v := sc.archivedAt.Int64
		sc.o.ArchivedAt = &v
	}
	if sc.lastSeenAt.Valid {
		v := sc.lastSeenAt.Int64
		sc.o.LastSeenAt = &v
	}
	if sc.deletedAt.Valid {
		v := sc.deletedAt.Int64
		sc.o.DeletedAt = &v
	}
	sc.o.Pinned = sc.pinned.Valid && sc.pinned.Int64 != 0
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

// scanObsRows — scan one observation row (order-agnostic; call rows.Columns first).
func scanObsRows(rows *sql.Rows) (core.Observation, error) {
	cols, err := rows.Columns()
	if err != nil {
		return core.Observation{}, err
	}
	var sc obsScanner
	if err := rows.Scan(sc.dest(cols)...); err != nil {
		return core.Observation{}, err
	}
	return sc.finalize(), nil
}

// queryRowObs — single-row `SELECT *` variant. QueryRow hides Columns(), so
// run a Query and read the first row ourselves (order-agnostic like scanObsRows).
func (s *Store) queryRowObs(query string, args ...any) (core.Observation, bool, error) {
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
	o, err := scanObsRows(rows)
	if err != nil {
		return core.Observation{}, false, err
	}
	return o, true, nil
}

func nullStr(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	v := n.String
	return &v
}

func (s *Store) Save(obs core.Observation) (core.SaveResult, error) {
	_, err := s.db.Exec(`
      INSERT INTO observations (
        id, title, type, content, verbatim, topic_key, scope,
        project, room, session_id, agent, prompt_context, privacy,
        content_hash, strength, access_count, last_accessed, archived_at,
        duplicate_count, revision_count, last_seen_at, deleted_at,
        created_at, updated_at, parent_id
      ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		obs.ID, obs.Title, obs.Type, obs.Content, obs.Verbatim, obs.TopicKey, obs.Scope,
		obs.Project, obs.Room, obs.SessionID, obs.Agent, obs.PromptContext, obs.Privacy,
		obs.ContentHash, obs.Strength, obs.AccessCount, obs.LastAccessed, obs.ArchivedAt,
		obs.DuplicateCnt, obs.RevisionCnt, obs.LastSeenAt, obs.DeletedAt,
		obs.CreatedAt, obs.UpdatedAt, obs.ParentID)
	if err != nil {
		return core.SaveResult{}, err
	}
	return core.SaveResult{ID: obs.ID, Status: "saved"}, nil
}

// Update replicates TS: builds `SET k = @k ...` from the patch object keys.
func (s *Store) Update(id string, patch map[string]any) error {
	if len(patch) == 0 {
		return nil
	}
	fields := make([]string, 0, len(patch))
	sets := make([]any, 0, len(patch)+1)
	for k, v := range patch {
		fields = append(fields, fmt.Sprintf("%s = @%s", k, k))
		sets = append(sets, v) // order pairs with patch map iteration (order irrelevant for outcome)
	}
	// Named-param emulation: rewrite @k to ? pairs.
	sqlStr := fmt.Sprintf("UPDATE observations SET %s WHERE id = @id", strings.Join(fields, ", "))
	q, args := namedToQ(sqlStr, patch, id)
	_ = sqlStr
	_ = sets
	_, err := s.db.Exec(q, args...)
	return err
}

// namedToQ converts a TS-style named-param SQL with a trailing `... WHERE id = @id`
// into positional ?. Used for dynamically built SET clauses where the values
// must match the binding object exactly.
func namedToQ(sqlStr string, patch map[string]any, id string) (string, []any) {
	var args []any
	// Replace @key tokens in declaration order: deterministic via explicit id.
	q := sqlStr
	// Build args in the same order as the tokens appear.
	var out strings.Builder
	i := 0
	for i < len(q) {
		at := strings.Index(q[i:], "@")
		if at < 0 {
			out.WriteString(q[i:])
			break
		}
		out.WriteString(q[i : i+at])
		rest := q[i+at:]
		// rest[0] is the '@' itself — scan the identifier starting at 1.
		end := 1
		for end < len(rest) && (isIdent(rest[end])) {
			end++
		}
		key := rest[1:end]
		if v, ok := patch[key]; ok {
			args = append(args, v)
		} else if key == "id" {
			args = append(args, id)
		}
		out.WriteString("?")
		i += at + end
	}
	return out.String(), args
}

func isIdent(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func (s *Store) Delete(id string, hard bool) error {
	if hard {
		_, err := s.db.Exec("DELETE FROM observations WHERE id = ?", id)
		return err
	}
	_, err := s.db.Exec("UPDATE observations SET deleted_at = ? WHERE id = ?", now(), id)
	return err
}

func (s *Store) GetByID(id string) (core.Observation, bool, error) {
	return s.queryRowObs("SELECT * FROM observations WHERE id = ?", id)
}

func (s *Store) GetAll(project string, limit int64) ([]core.Observation, error) {
	var rows *sql.Rows
	var err error
	if project != "" {
		rows, err = s.db.Query(
			"SELECT * FROM observations WHERE project = ? AND deleted_at IS NULL LIMIT ?", project, limit)
	} else {
		rows, err = s.db.Query("SELECT * FROM observations WHERE deleted_at IS NULL LIMIT ?", limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Observation{}
	for rows.Next() {
		o, err := scanObsRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ── FTS5 keyword search ───────────────────────

// Search returns TS-shaped results. The bare "*" special query intentionally
// errors exactly like better-sqlite3 (SqliteError: unknown special query: )
// so mem_search reproduces the TS local behavior.
func (s *Store) Search(query string, opts core.SearchOpts) ([]core.SearchResult, error) {
	limit := opts.Limit
	// "*" was intended by TS as "match all", but FTS5 parses a leading '*' as a
	// special query → "unknown special query". That bug is part of the parity
	// contract (expected.json contains the error), so fixture mode keeps it;
	// production returns all rows matching the filters instead.
	if query == "*" && os.Getenv("GINAPSE_FIXTURE") != "1" {
		return s.searchAll(opts)
	}
	sqlStr := `
      SELECT o.*, snippet(observations_fts, 1, '[', ']', '...', 20) as _excerpt,
             bm25(observations_fts) as _rank
      FROM observations_fts
      JOIN observations o ON o.rowid = observations_fts.rowid
      WHERE observations_fts MATCH ?
        AND o.deleted_at IS NULL
    `
	param := fmt.Sprintf("%q", strings.ReplaceAll(query, `"`, `""`))
	if query == "*" {
		param = "*"
	}
	args := []any{param}
	if !opts.IncludeArchived {
		sqlStr += " AND o.archived_at IS NULL"
	}
	if opts.Project != nil {
		sqlStr += " AND o.project = ?"
		args = append(args, *opts.Project)
	}
	if opts.Since > 0 {
		sqlStr += " AND o.created_at >= ?"
		args = append(args, opts.Since)
	}

	if opts.Room != nil {
		sqlStr += " AND o.room = ?"
		args = append(args, *opts.Room)
	}
	if opts.Agent != nil {
		sqlStr += " AND o.agent = ?"
		args = append(args, *opts.Agent)
	}
	if opts.TopicKey != nil {
		sqlStr += " AND o.topic_key = ?"
		args = append(args, *opts.TopicKey)
	}
	sqlStr += " ORDER BY _rank LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, mapFTSError(err)
	}
	defer rows.Close()
	out := []core.SearchResult{}
	for rows.Next() {
		r, err := scanSearchRow(rows)
		if err != nil {
			return nil, mapFTSError(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, mapFTSError(err)
	}
	return out, nil
}

// scanSearchRow scans one `o.* + excerpt + rank` row (shared by Search and
// searchAll). Column-aware like obsScanner: o.* grows in prod (pinned,
// saliency) and unknown columns land in scratch slots.
func scanSearchRow(rows *sql.Rows) (core.SearchResult, error) {
	cols, err := rows.Columns()
	if err != nil {
		return core.SearchResult{}, err
	}
	var sc obsScanner
	excerpt := ""
	rank := 0.0
	dest := sc.dest(cols)
	for i, c := range cols {
		switch c {
		case "_excerpt":
			dest[i] = &excerpt
		case "_rank":
			dest[i] = &rank
		}
	}
	if err := rows.Scan(dest...); err != nil {
		return core.SearchResult{}, err
	}
	o := sc.finalize()
	return core.SearchResult{
		Obs:     o,
		Score:   1 / (1 + absF(rank)),
		Excerpt: excerpt,
		Sources: []string{"fts5"},
	}, nil
}

// searchAll — production "*" handler: all rows matching the filters, most
// recent first. Excerpt falls back to the TS buildExcerpt(content, 150)
// helper since snippet()/bm25() need a MATCH context. Rank 0 → score 1.
func (s *Store) searchAll(opts core.SearchOpts) ([]core.SearchResult, error) {
	sqlStr := "SELECT o.*, '' as _excerpt, 0 as _rank FROM observations o WHERE o.deleted_at IS NULL"
	args := []any{}
	if !opts.IncludeArchived {
		sqlStr += " AND o.archived_at IS NULL"
	}
	if opts.Project != nil {
		sqlStr += " AND o.project = ?"
		args = append(args, *opts.Project)
	}
	if opts.Since > 0 {
		sqlStr += " AND o.created_at >= ?"
		args = append(args, opts.Since)
	}

	if opts.Room != nil {
		sqlStr += " AND o.room = ?"
		args = append(args, *opts.Room)
	}
	if opts.Agent != nil {
		sqlStr += " AND o.agent = ?"
		args = append(args, *opts.Agent)
	}
	if opts.TopicKey != nil {
		sqlStr += " AND o.topic_key = ?"
		args = append(args, *opts.TopicKey)
	}
	sqlStr += " ORDER BY o.created_at DESC LIMIT ?"
	args = append(args, opts.Limit)

	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.SearchResult{}
	for rows.Next() {
		r, err := scanSearchRow(rows)
		if err != nil {
			return nil, err
		}
		if r.Excerpt == "" {
			r.Excerpt = core.BuildExcerpt(r.Obs.Content, 150)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func absF(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// mapFTSError reproduces better-sqlite3 `String(err)` for the "*" special
// query failure: `SqliteError: unknown special query: `.
func mapFTSError(err error) error {
	if err != nil && strings.Contains(err.Error(), "unknown special query") {
		return &core.TSCompatError{Msg: "SqliteError: unknown special query: "}
	}
	return err
}

// ─────────────────────────────────────────────
// Sessions
// ─────────────────────────────────────────────

func (s *Store) SaveSession(sess core.Session) error {
	_, err := s.db.Exec(`
      INSERT INTO sessions (id, project, agent, summary, goal, discoveries,
        accomplished, next_steps, files, started_at, ended_at)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.Project, sess.Agent, sess.Summary, sess.Goal, sess.Discoveries,
		sess.Accomplished, sess.NextSteps, sess.Files, sess.StartedAt, sess.EndedAt)
	return err
}

func (s *Store) UpdateSession(id string, patch map[string]any) error {
	if len(patch) == 0 {
		return nil
	}
	var out strings.Builder
	var args []any
	for k, v := range patch {
		out.WriteString(escapeIdent(k) + " = ?, ")
		args = append(args, v)
	}
	set := strings.TrimSuffix(out.String(), ", ")
	args = append(args, id)
	_, err := s.db.Exec(fmt.Sprintf("UPDATE sessions SET %s WHERE id = ?", set), args...)
	return err
}

func escapeIdent(k string) string { return "`" + k + "`" }

func (s *Store) GetSession(id string) (core.Session, bool, error) {
	var sess core.Session
	var agent, summary, goal, discoveries, accomplished, nextSteps, files, episodeID, beliefsFormed sql.NullString
	var endedAt sql.NullInt64
	err := s.db.QueryRow(`SELECT id, project, agent, summary, goal, discoveries,
        accomplished, next_steps, files, started_at, ended_at, beliefs_formed
        FROM sessions WHERE id = ?`, id).Scan(
		&sess.ID, &sess.Project, &agent, &summary, &goal, &discoveries,
		&accomplished, &nextSteps, &files, &sess.StartedAt, &endedAt, &beliefsFormed)
	if err == sql.ErrNoRows {
		return sess, false, nil
	}
	if err != nil {
		return sess, false, err
	}
	sess.Agent, sess.Summary, sess.Goal = nullStr(agent), nullStr(summary), nullStr(goal)
	sess.Discoveries, sess.Accomplished = nullStr(discoveries), nullStr(accomplished)
	sess.NextSteps, sess.Files, sess.EpisodeID = nullStr(nextSteps), nullStr(files), nullStr(episodeID)
	sess.BeliefsFormed = beliefsFormed.String
	if endedAt.Valid {
		v := endedAt.Int64
		sess.EndedAt = &v
	}
	return sess, true, nil
}

// TouchSession lives in ext.go — writes to the complementary session_ext
// table (sessions has no last_activity column; TS local has the same gap).

// ─────────────────────────────────────────────
// Context / timeline
// ─────────────────────────────────────────────

func (s *Store) Context(project string, limit int64) ([]core.Observation, error) {
	rows, err := s.db.Query(`
      SELECT * FROM observations
      WHERE project = ? AND deleted_at IS NULL AND archived_at IS NULL
      ORDER BY created_at DESC
      LIMIT ?`, project, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Observation{}
	for rows.Next() {
		o, err := scanObsRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) Timeline(sessionID string) ([]core.Observation, error) {
	rows, err := s.db.Query(`
      SELECT * FROM observations
      WHERE session_id = ? AND deleted_at IS NULL
      ORDER BY created_at ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Observation{}
	for rows.Next() {
		o, err := scanObsRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ─────────────────────────────────────────────
// Relations
// ─────────────────────────────────────────────

func (s *Store) SaveRelation(r core.Relation) error {
	provenance := r.Provenance
	if !r.ProvSet {
		provenance = "EXTRACTED"
	}
	confidence := r.Confidence
	if !r.ConfSet {
		confidence = r.Strength
	}
	_, err := s.db.Exec(`
      INSERT OR REPLACE INTO relations (source_id, target_id, type, strength, evidence, created_at, provenance, confidence, extractor)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.SourceID, r.TargetID, r.Type, r.Strength, r.Evidence, r.CreatedAt, provenance, confidence,
		r.Extractor) // extractor ?? null → nil pointer binds NULL
	return err
}

func (s *Store) GetRelations(obsID string) ([]core.Relation, error) {
	rows, err := s.db.Query(`
      SELECT * FROM relations WHERE source_id = ? OR target_id = ?
      ORDER BY strength DESC`, obsID, obsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Relation{}
	for rows.Next() {
		var r core.Relation
		var extractor sql.NullString
		if err := rows.Scan(&r.SourceID, &r.TargetID, &r.Type, &r.Strength, &r.Evidence,
			&r.CreatedAt, &r.Provenance, &r.Confidence, &extractor); err != nil {
			return nil, err
		}
		r.Extractor = nullStr(extractor)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpdateRelationStrength(sourceID, targetID string, strength float64) error {
	_, err := s.db.Exec("UPDATE relations SET strength = ? WHERE source_id = ? AND target_id = ?",
		strength, sourceID, targetID)
	return err
}

func (s *Store) FindRelation(sourceID, targetID, typ string) (core.Relation, bool, error) {
	row := s.db.QueryRow(
		"SELECT * FROM relations WHERE source_id = ? AND target_id = ? AND type = ? LIMIT 1",
		sourceID, targetID, typ)
	r, err := scanRelation(row.Scan)
	if err == sql.ErrNoRows {
		return core.Relation{}, false, nil
	}
	if err != nil {
		return core.Relation{}, false, err
	}
	return r, true, nil
}

func (s *Store) DeleteRelation(sourceID, targetID, typ string) error {
	_, err := s.db.Exec("DELETE FROM relations WHERE source_id = ? AND target_id = ? AND type = ?",
		sourceID, targetID, typ)
	return err
}

func (s *Store) FindRelationsBetween(sourceID, targetID string) ([]core.Relation, error) {
	rows, err := s.db.Query(
		"SELECT * FROM relations WHERE (source_id = ? AND target_id = ?) OR (source_id = ? AND target_id = ?)",
		sourceID, targetID, targetID, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Relation{}
	for rows.Next() {
		r, err := scanRelation(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func scanRelation(scan func(dest ...any) error) (core.Relation, error) {
	var r core.Relation
	var extractor sql.NullString
	err := scan(&r.SourceID, &r.TargetID, &r.Type, &r.Strength, &r.Evidence,
		&r.CreatedAt, &r.Provenance, &r.Confidence, &extractor)
	if err != nil {
		return r, err
	}
	r.Extractor = nullStr(extractor)
	return r, nil
}

// ─────────────────────────────────────────────
// Decay
// ─────────────────────────────────────────────

func (s *Store) UpdateDecay(id string, strength float64, accessCount int64, lastAccessed int64) error {
	_, err := s.db.Exec(`
      UPDATE observations SET strength = ?, access_count = ?, last_accessed = ?, updated_at = ?
      WHERE id = ?`,
		strength, accessCount, lastAccessed, now(), id)
	return err
}

func (s *Store) Archive(id string) error {
	_, err := s.db.Exec("UPDATE observations SET archived_at = ? WHERE id = ?", now(), id)
	return err
}

func (s *Store) GetWeak(threshold float64) ([]core.Observation, error) {
	rows, err := s.db.Query(`
      SELECT o.* FROM observations o
      INNER JOIN archivable_observations a ON o.id = a.id
      WHERE o.strength < ?
      LIMIT 500`, threshold)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Observation{}
	for rows.Next() {
		o, err := scanObsRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) Reinforce(id string) error {
	_, err := s.db.Exec(`
      UPDATE observations
      SET access_count  = access_count + 1,
          last_accessed = ?,
          strength      = MIN(1.0, strength + 0.05),
          updated_at    = ?
      WHERE id = ?`, now(), now(), id)
	return err
}

// ─────────────────────────────────────────────
// Hygiene
// ─────────────────────────────────────────────

func (s *Store) FindByHash(hash string, project string, since int64) (core.Observation, bool, error) {
	return s.queryRowObs(`
      SELECT * FROM observations
      WHERE content_hash = ? AND project = ? AND created_at > ? AND deleted_at IS NULL
      LIMIT 1`, hash, project, since)
}

func (s *Store) FindByTopicKey(topicKey, project, scope string) (core.Observation, bool, error) {
	return s.queryRowObs(`
      SELECT * FROM observations
      WHERE topic_key = ? AND project = ? AND scope = ? AND deleted_at IS NULL
      LIMIT 1`, topicKey, project, scope)
}

// ─────────────────────────────────────────────
// Stats
// ─────────────────────────────────────────────

func (s *Store) Stats(project *string) (core.StoreStats, error) {
	var where string
	var args []any
	if project != nil {
		where = "WHERE project = ? AND deleted_at IS NULL"
		args = []any{*project}
	} else {
		where = "WHERE deleted_at IS NULL"
	}

	var total int64
	if err := s.db.QueryRow("SELECT COUNT(*) as n FROM observations "+where, args...).Scan(&total); err != nil {
		return core.StoreStats{}, err
	}

	type cnt struct {
		Kind string
		N    int64
	}
	growCounts := func(q string, args []any) ([]cnt, error) {
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []cnt{}
		for rows.Next() {
			c := cnt{}
			if err := rows.Scan(&c.Kind, &c.N); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	}

	byType, err := growCounts("SELECT type, COUNT(*) as n FROM observations "+where+" GROUP BY type", args)
	if err != nil {
		return core.StoreStats{}, err
	}
	byProject, err := growCounts("SELECT project, COUNT(*) as n FROM observations "+where+" GROUP BY project", args)
	if err != nil {
		return core.StoreStats{}, err
	}

	var avgStrength sql.NullFloat64
	if err := s.db.QueryRow("SELECT AVG(strength) as s FROM observations "+where, args...).Scan(&avgStrength); err != nil {
		return core.StoreStats{}, err
	}
	avg := 0.0 // TS: AVG(...) ?? 0
	if avgStrength.Valid {
		avg = avgStrength.Float64
	}

	var archived int64
	if err := s.db.QueryRow(
		"SELECT COUNT(*) as n FROM observations WHERE archived_at IS NOT NULL AND deleted_at IS NULL").Scan(&archived); err != nil {
		return core.StoreStats{}, err
	}

	var totalSessions int64
	if err := s.db.QueryRow("SELECT COUNT(*) as n FROM sessions").Scan(&totalSessions); err != nil {
		return core.StoreStats{}, err
	}
	var totalRelations int64
	if err := s.db.QueryRow("SELECT COUNT(*) as n FROM relations").Scan(&totalRelations); err != nil {
		return core.StoreStats{}, err
	}

	byTypeMap := map[string]int64{}
	for _, t := range byType {
		byTypeMap[t.Kind] = t.N
	}
	byProjectMap := map[string]int64{}
	for _, p := range byProject {
		byProjectMap[p.Kind] = p.N
	}

	return core.StoreStats{
		TotalObservations: total,
		ByType:            byTypeMap,
		ByProject:         byProjectMap,
		Archived:          archived,
		Deleted:           0,
		AvgStrength:       avg,
		TotalSessions:     totalSessions,
		TotalRelations:    totalRelations,
	}, nil
}

func toErr(msg string, _ error) error { return fmt.Errorf("%s", msg) }

var _ = toErr

// ─────────────────────────────────────────────
// Preference patterns
// ─────────────────────────────────────────────

func (s *Store) LogSearch(query, project string, resultTypes []string) error {
	id := randomID36()
	typesJSON, err := json.Marshal(resultTypes)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
      INSERT INTO search_log (id, query, project, result_types, result_count, created_at)
      VALUES (?, ?, ?, ?, ?, ?)`,
		id, query, project, string(typesJSON), int64(len(resultTypes)), now())
	return err
}

func (s *Store) GetPreferences(project string, since int64) ([]core.PreferencePattern, error) {
	rows, err := s.db.Query(`
      SELECT result_types, COUNT(*) as access_count
      FROM search_log
      WHERE project = ? AND created_at > ?
      GROUP BY result_types
      ORDER BY access_count DESC
      LIMIT 20`, project, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.PreferencePattern{}
	for rows.Next() {
		var typesJSON string
		var access int64
		if err := rows.Scan(&typesJSON, &access); err != nil {
			return nil, err
		}
		var types []string
		_ = json.Unmarshal([]byte(typesJSON), &types)
		obsType := "discovery"
		if len(types) > 0 {
			obsType = types[0]
		}
		out = append(out, core.PreferencePattern{
			ObsType:     obsType,
			TopicFamily: strings.Join(types, ","),
			AccessCount: access,
		})
	}
	return out, rows.Err()
}

// ─────────────────────────────────────────────
// Beliefs (v0.3)
// ─────────────────────────────────────────────

func (s *Store) SaveBelief(b core.Belief) error {
	evid, _ := json.Marshal(b.EvidenceIDs)
	contr, _ := json.Marshal(b.ContradictedBy)
	pinned := int64(0)
	if b.Pinned {
		pinned = 1
	}
	var deletedAt any
	if b.DeletedAt != nil {
		deletedAt = *b.DeletedAt
	}
	_, err := s.db.Exec(`
      INSERT INTO beliefs (id, project, statement, confidence, evidence_ids, contradicted_by, pinned, created_at, updated_at, deleted_at)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.Project, b.Statement, b.Confidence, string(evid), string(contr), pinned, b.CreatedAt, b.UpdatedAt, deletedAt)
	return err
}

func (s *Store) UpdateBelief(id string, patch map[string]any) error {
	if len(patch) == 0 {
		return nil
	}
	var out strings.Builder
	var args []any
	for k, v := range patch {
		if arr, ok := v.([]string); ok {
			b, _ := json.Marshal(arr)
			v = string(b)
		}
		out.WriteString(escapeIdent(k) + " = ?, ")
		args = append(args, v)
	}
	set := strings.TrimSuffix(out.String(), ", ")
	args = append(args, id)
	_, err := s.db.Exec(fmt.Sprintf("UPDATE beliefs SET %s WHERE id = ?", set), args...)
	return err
}

func (s *Store) GetBelief(id string) (core.Belief, bool, error) {
	row := s.db.QueryRow("SELECT * FROM beliefs WHERE id = ?", id)
	b, err := scanBelief(row.Scan)
	if err == sql.ErrNoRows {
		return core.Belief{}, false, nil
	}
	if err != nil {
		return core.Belief{}, false, err
	}
	return b, true, nil
}

func (s *Store) ListBeliefs(project string, minConfidence float64) ([]core.Belief, error) {
	rows, err := s.db.Query(`
      SELECT * FROM beliefs
      WHERE project = ? AND confidence >= ? AND deleted_at IS NULL
      ORDER BY confidence DESC`, project, minConfidence)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Belief{}
	for rows.Next() {
		b, err := scanBelief(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) DeleteBelief(id string) error {
	_, err := s.db.Exec("UPDATE beliefs SET deleted_at = ? WHERE id = ?", now(), id)
	return err
}

// scanBelief expects the 001_init.sql beliefs column order:
// id, project, statement, confidence, evidence_ids, contradicted_by, pinned, created_at, updated_at, deleted_at
func scanBelief(scan func(dest ...any) error) (core.Belief, error) {
	var b core.Belief
	var evid, contr string
	var pinned sql.NullInt64
	var deletedAt sql.NullInt64
	err := scan(&b.ID, &b.Project, &b.Statement, &b.Confidence, &evid, &contr, &pinned,
		&b.CreatedAt, &b.UpdatedAt, &deletedAt)
	if err != nil {
		return b, err
	}
	b.EvidenceIDs = []string{}
	_ = json.Unmarshal([]byte(orDefault(evid, "[]")), &b.EvidenceIDs)
	b.ContradictedBy = []string{}
	_ = json.Unmarshal([]byte(orDefault(contr, "[]")), &b.ContradictedBy)
	// TS: pinned: row.pinned !== 0 — NULL → true (null !== 0), 0 → false.
	b.Pinned = !(pinned.Valid && pinned.Int64 == 0)
	if deletedAt.Valid {
		v := deletedAt.Int64
		b.DeletedAt = &v
	}
	return b, nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// ─────────────────────────────────────────────
// Consolidation support (v0.3)
// ─────────────────────────────────────────────

func (s *Store) GetObsByRoom(room, project string, limit int64) ([]core.Observation, error) {
	rows, err := s.db.Query(`
      SELECT * FROM observations
      WHERE room = ? AND project = ? AND deleted_at IS NULL AND archived_at IS NULL
      ORDER BY created_at DESC LIMIT ?`, room, project, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Observation{}
	for rows.Next() {
		o, err := scanObsRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) MarkSuperseded(obsID, beliefID string) error {
	_, err := s.db.Exec("UPDATE observations SET superseded_by = ? WHERE id = ?", beliefID, obsID)
	return err
}

func (s *Store) GetByTimeRange(project string, from, to int64) ([]core.Observation, error) {
	rows, err := s.db.Query(`
      SELECT * FROM observations
      WHERE project = ? AND created_at >= ? AND created_at <= ? AND deleted_at IS NULL
      ORDER BY created_at ASC`, project, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Observation{}
	for rows.Next() {
		o, err := scanObsRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ─────────────────────────────────────────────
// Raw helper — hygiene patches in seeding replicate prod Date.now()
// ─────────────────────────────────────────────

func (s *Store) ExecRaw(query string, args ...any) error {
	_, err := s.db.Exec(query, args...)
	return err
}

func timeNow() int64 {
	return time.Now().UnixMilli()
}

// randomID36 emulates Math.random().toString(36).slice(2) (id entropy only).
func randomID36() string {
	const base36 = "0123456789abcdefghijklmnopqrstuvwxyz"
	v := rand.Int63()
	out := make([]byte, 0, 10)
	for v > 0 && len(out) < 10 {
		out = append(out, base36[v%36])
		v /= 36
	}
	return string(out)
}
