package clickhouse

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"unicode"

	"strings"
	"time"

	"ginapse-go/internal/core"
)

func nowMs() int64 { return time.Now().UnixMilli() }

// obsColumns — every column the adapter reads or writes. The same list drives
// the INSERT column clause and the JSONEachRow key order.
var obsColumns = []string{
	"id", "title", "type", "content", "verbatim", "topic_key", "scope", "project",
	"room", "session_id", "agent", "prompt_context", "privacy", "content_hash",
	"strength", "access_count", "last_accessed", "archived_at",
	"duplicate_count", "revision_count", "last_seen_at", "deleted_at",
	"created_at", "updated_at", "saliency", "pinned", "relation_degree",
	"contradiction_count", "project_centrality", "evidence_count",
	"merged_from", "superseded_by", "parent_id",
}

var sessionColumns = []string{
	"id", "project", "agent", "summary", "goal", "discoveries", "accomplished",
	"next_steps", "files", "started_at", "ended_at", "last_activity",
	"beliefs_formed", "episode_id", "updated_at",
}

var relationColumns = []string{
	"source_id", "target_id", "type", "strength", "evidence", "created_at",
	"updated_at", "provenance", "confidence", "extractor",
}

var beliefColumns = []string{
	"id", "project", "statement", "confidence", "evidence_ids", "contradicted_by",
	"pinned", "created_at", "updated_at", "deleted_at",
}

func obsToMap(o core.Observation) map[string]any {
	pinned := 0
	if o.Pinned {
		pinned = 1
	}
	return map[string]any{
		"id": o.ID, "title": o.Title, "type": o.Type, "content": o.Content,
		"verbatim": derefString(o.Verbatim), "topic_key": derefString(o.TopicKey),
		"scope": o.Scope, "project": o.Project, "room": derefString(o.Room),
		"session_id": o.SessionID, "agent": derefString(o.Agent),
		"prompt_context": derefString(o.PromptContext), "privacy": o.Privacy,
		"content_hash": o.ContentHash, "strength": o.Strength,
		"access_count": o.AccessCount, "last_accessed": o.LastAccessed,
		"archived_at": derefInt64(o.ArchivedAt), "duplicate_count": o.DuplicateCnt,
		"revision_count": o.RevisionCnt, "last_seen_at": derefInt64(o.LastSeenAt),
		"deleted_at": derefInt64(o.DeletedAt), "created_at": o.CreatedAt,
		"updated_at": o.UpdatedAt, "saliency": o.Saliency, "pinned": pinned,
		"relation_degree": o.RelationDegree, "contradiction_count": o.ContradictionCount,
		"project_centrality": o.ProjectCentrality, "evidence_count": o.EvidenceCount,
		"merged_from": "", "superseded_by": derefString(o.SupersededBy),
		"parent_id": derefString(o.ParentID),
	}
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefInt64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func mapToObs(row map[string]any) core.Observation {
	return core.Observation{
		ID:                 toString(row["id"]),
		Title:              toString(row["title"]),
		Type:               toString(row["type"]),
		Content:            toString(row["content"]),
		Verbatim:           strPtrOrNil(toString(row["verbatim"])),
		TopicKey:           strPtrOrNil(toString(row["topic_key"])),
		Scope:              toString(row["scope"]),
		Project:            toString(row["project"]),
		Room:               strPtrOrNil(toString(row["room"])),
		SessionID:          toString(row["session_id"]),
		Agent:              strPtrOrNil(toString(row["agent"])),
		PromptContext:      strPtrOrNil(toString(row["prompt_context"])),
		Privacy:            toString(row["privacy"]),
		ContentHash:        toString(row["content_hash"]),
		Strength:           toFloat64(row["strength"]),
		AccessCount:        toInt64(row["access_count"]),
		LastAccessed:       toInt64(row["last_accessed"]),
		ArchivedAt:         int64PtrOrNil(toInt64(row["archived_at"])),
		SupersededBy:       strPtrOrNil(toString(row["superseded_by"])),
		ParentID:           strPtrOrNil(toString(row["parent_id"])),
		DuplicateCnt:       toInt64(row["duplicate_count"]),
		RevisionCnt:        toInt64(row["revision_count"]),
		LastSeenAt:         int64PtrOrNil(toInt64(row["last_seen_at"])),
		DeletedAt:          int64PtrOrNil(toInt64(row["deleted_at"])),
		CreatedAt:          toInt64(row["created_at"]),
		UpdatedAt:          toInt64(row["updated_at"]),
		Pinned:             toInt64(row["pinned"]) != 0,
		Saliency:           toFloat64(row["saliency"]),
		RelationDegree:     toInt64(row["relation_degree"]),
		ContradictionCount: toInt64(row["contradiction_count"]),
		ProjectCentrality:  toFloat64(row["project_centrality"]),
		EvidenceCount:      toInt64(row["evidence_count"]),
	}
}

// ── Observations ─────────────────────────────────────────────────

func (s *Store) Save(o core.Observation) (core.SaveResult, error) {
	if err := s.insertRows("observations", obsColumns, []map[string]any{obsToMap(o)}); err != nil {
		return core.SaveResult{}, err
	}
	if err := s.upsertFTSDocument(o.Project, o.ID, o.Title, o.Content); err != nil {
		return core.SaveResult{}, fmt.Errorf("save %s: update FTS stats: %w", o.ID, err)
	}
	return core.SaveResult{ID: o.ID, Status: "saved"}, nil
}

func (s *Store) GetByID(id string) (core.Observation, bool, error) {
	rows, err := s.selectMaps("SELECT * FROM observations FINAL WHERE id = {id:String} LIMIT 1",
		map[string]string{"id": id})
	if err != nil {
		return core.Observation{}, false, err
	}
	if len(rows) == 0 {
		return core.Observation{}, false, nil
	}
	return mapToObs(rows[0]), true, nil
}

// selectObsRow — raw row, for read-merge-write updates (keeps every column).
func (s *Store) selectObsRow(id string) (map[string]any, bool, error) {
	rows, err := s.selectMaps("SELECT * FROM observations FINAL WHERE id = {id:String} LIMIT 1",
		map[string]string{"id": id})
	if err != nil {
		return nil, false, err
	}
	if len(rows) == 0 {
		return nil, false, nil
	}
	return rows[0], true, nil
}

// Update — ClickHouse is append-only: read, merge the patch, insert a new row
// with a fresh updated_at (the ReplacingMergeTree version column).
func (s *Store) Update(id string, patch map[string]any) error {
	return s.update(id, patch, true)
}

// updateState — state-only writes (decay, archive): keep the updated_at that
// was read. Write rule (migrations/other-engines/clickhouse.sql header): only
// content changes bump the ReplacingMergeTree version; a stale access write
// that bumps updated_at would overwrite a newer concurrent edit (lost update,
// verified on chDB 26.11).
func (s *Store) updateState(id string, patch map[string]any) error {
	return s.update(id, patch, false)
}

func (s *Store) update(id string, patch map[string]any, bumpVersion bool) error {
	row, found, err := s.selectObsRow(id)
	if err != nil || !found {
		return err
	}
	applyPatch(row, patch)
	row["id"] = id
	if bumpVersion {
		row["updated_at"] = nowMs()
	}
	if err := s.insertRows("observations", obsColumns, []map[string]any{row}); err != nil {
		return err
	}
	// Rebuild FTS stats only when title/content changed.
	_, hasTitle := patch["title"]
	_, hasContent := patch["content"]
	if !hasTitle && !hasContent {
		return nil
	}
	return s.upsertFTSDocument(toString(row["project"]), id, toString(row["title"]), toString(row["content"]))
}

func applyPatch(row map[string]any, patch map[string]any) {
	for key, value := range patch {
		if key == "id" {
			continue
		}
		// CH integer columns (pinned, counts) reject JSON booleans.
		if b, ok := value.(bool); ok {
			if b {
				row[key] = 1
			} else {
				row[key] = 0
			}
			continue
		}
		if values, ok := value.([]string); ok {
			encoded, _ := marshalJSONArray(values)
			row[key] = encoded
			continue
		}
		if values, ok := value.([]any); ok {
			encoded, _ := json.Marshal(values)
			row[key] = string(encoded)
			continue
		}
		row[key] = value
	}
}

func (s *Store) Delete(id string, hard bool) error {
	project, err := s.ftsProjectForID(id)
	if err != nil {
		return err
	}
	if hard {
		if err := s.exec("DELETE FROM observations WHERE id = {id:String}", map[string]string{"id": id}); err != nil {
			return err
		}
	} else if err := s.Update(id, map[string]any{"deleted_at": nowMs()}); err != nil {
		return err
	}
	if project == "" {
		return nil
	}
	return s.deleteFTSDocument(project, id)
}

// ftsProjectForID returns the project of the observation, or "" if it does not exist.
func (s *Store) ftsProjectForID(id string) (string, error) {
	rows, err := s.selectMaps("SELECT project FROM observations FINAL WHERE id = {id:String} LIMIT 1",
		map[string]string{"id": id})
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", nil
	}
	return toString(rows[0]["project"]), nil
}

func (s *Store) GetAll(project string, limit int64) ([]core.Observation, error) {
	if limit <= 0 {
		limit = 1000
	}
	query := "SELECT * FROM observations FINAL WHERE deleted_at = 0"
	params := map[string]string{"limit": fmt.Sprint(limit)}
	if project != "" {
		query += " AND project = {project:String}"
		params["project"] = project
	}
	query += " LIMIT {limit:UInt64}"
	rows, err := s.selectMaps(query, params)
	if err != nil {
		return nil, err
	}
	out := make([]core.Observation, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapToObs(row))
	}
	return out, nil
}

func (s *Store) Search(query string, opts core.SearchOpts) ([]core.SearchResult, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	terms := strings.Fields(strings.TrimSpace(query))
	// "*" means "match all" (hybrid temporal-proximity signal). SQLite prod
	// does the same via searchAll; ClickHouse hasToken rejects '*' as a
	// separator, so drop the token conditions entirely.
	if len(terms) == 1 && terms[0] == "*" {
		terms = nil
	}
	// hasToken falla con needles que contengan separadores/whitespace
	// (p. ej. puntuación unicode de las preguntas LoCoMo): dejar solo
	// letras y números en cada término.
	clean := terms[:0]
	for _, t := range terms {
		t = strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsNumber(r) {
				return r
			}
			return -1
		}, t)
		if t != "" {
			clean = append(clean, t)
		}
	}
	terms = clean
	conditions := []string{"deleted_at = 0"}
	params := map[string]string{"limit": fmt.Sprint(limit)}

	if !opts.IncludeArchived {
		conditions = append(conditions, "archived_at = 0")
	}
	if opts.Project != nil && *opts.Project != "" {
		conditions = append(conditions, "project = {project:String}")
		params["project"] = *opts.Project
	}
	if opts.Since > 0 {
		conditions = append(conditions, "created_at >= {since:Int64}")
		params["since"] = fmt.Sprint(opts.Since)
	}
	if opts.Room != nil && *opts.Room != "" {
		conditions = append(conditions, "room = {room:String}")
		params["room"] = *opts.Room
	}
	if opts.Agent != nil && *opts.Agent != "" {
		conditions = append(conditions, "agent = {agent:String}")
		params["agent"] = *opts.Agent
	}
	if opts.TopicKey != nil && *opts.TopicKey != "" {
		conditions = append(conditions, "topic_key = {topic_key:String}")
		params["topic_key"] = *opts.TopicKey
	}

	scoreParts := make([]string, 0, len(terms))
	idxTerms := make([]string, 0, len(terms))
	for i, term := range terms {
		name := fmt.Sprintf("t%d", i)
		params[name] = term
		placeholder := "{" + name + ":String}"
		idxTerms = append(idxTerms, "'"+strings.ToLower(term)+"'")
		scoreParts = append(scoreParts, fmt.Sprintf(
			"((positionCaseInsensitiveUTF8(title, %[1]s) > 0) * 2 + (positionCaseInsensitiveUTF8(content, %[1]s) > 0))",
			placeholder))
	}
	// Candidato via text index invertido (CH >= 26.2). El índice va sobre
	// lower(col); el literal de array es seguro sin escape porque los términos
	// ya vienen saneados a letras/números y se pasan a minúsculas aquí.
	// Sin fallback de substring: hasAnyTokens en el WHERE
	// desactiva el pruning (verificado con EXPLAIN indexes = 1).
	if len(idxTerms) > 0 {
		arr := "[" + strings.Join(idxTerms, ", ") + "]"
		conditions = append(conditions, fmt.Sprintf(
			"(hasAnyTokens(lower(title), %[1]s) OR hasAnyTokens(lower(content), %[1]s) OR hasAnyTokens(lower(topic_key), %[1]s))",
			arr))
	}
	scoreExpr := "1"
	if len(scoreParts) > 0 {
		scoreExpr = strings.Join(scoreParts, " + ")
	}

	sql := fmt.Sprintf(`SELECT *, (%s) AS _score FROM observations FINAL
		WHERE %s ORDER BY _score DESC, strength DESC LIMIT {limit:UInt64}`,
		scoreExpr, strings.Join(conditions, " AND "))

	rows, err := s.selectMaps(sql, params)
	if err != nil {
		return nil, err
	}
	normalizer := float64(len(terms) * 3)
	if normalizer == 0 {
		normalizer = 1
	}
	out := make([]core.SearchResult, 0, len(rows))
	for _, row := range rows {
		obs := mapToObs(row)
		score := toFloat64(row["_score"]) / normalizer
		out = append(out, core.SearchResult{
			Obs: obs, Score: score,
			Excerpt: core.BuildExcerpt(obs.Content, 150),
			Sources: []string{"fts5"},
		})
	}
	return out, nil
}

func (s *Store) Context(project string, limit int64) ([]core.Observation, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.selectMaps(`SELECT * FROM observations FINAL
		WHERE project = {project:String} AND deleted_at = 0 AND archived_at = 0
		ORDER BY created_at DESC LIMIT {limit:UInt64}`,
		map[string]string{"project": project, "limit": fmt.Sprint(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Observation, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapToObs(row))
	}
	return out, nil
}

func (s *Store) Timeline(sessionID string) ([]core.Observation, error) {
	rows, err := s.selectMaps(`SELECT * FROM observations FINAL
		WHERE session_id = {session:String} AND deleted_at = 0 ORDER BY created_at ASC`,
		map[string]string{"session": sessionID})
	if err != nil {
		return nil, err
	}
	out := make([]core.Observation, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapToObs(row))
	}
	return out, nil
}

func (s *Store) GetObsByRoom(room, project string, limit int64) ([]core.Observation, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.selectMaps(`SELECT * FROM observations FINAL
		WHERE room = {room:String} AND project = {project:String}
		  AND deleted_at = 0 AND archived_at = 0
		ORDER BY created_at DESC LIMIT {limit:UInt64}`,
		map[string]string{"room": room, "project": project, "limit": fmt.Sprint(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Observation, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapToObs(row))
	}
	return out, nil
}

func (s *Store) GetByTimeRange(project string, from, to int64) ([]core.Observation, error) {
	rows, err := s.selectMaps(`SELECT * FROM observations FINAL
		WHERE project = {project:String} AND created_at >= {from:Int64}
		  AND created_at <= {to:Int64} AND deleted_at = 0 ORDER BY created_at ASC`,
		map[string]string{"project": project, "from": fmt.Sprint(from), "to": fmt.Sprint(to)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Observation, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapToObs(row))
	}
	return out, nil
}

func (s *Store) FindByHash(hash, project string, since int64) (core.Observation, bool, error) {
	rows, err := s.selectMaps(`SELECT * FROM observations FINAL
		WHERE content_hash = {hash:String} AND project = {project:String}
		  AND created_at > {since:Int64} AND deleted_at = 0 LIMIT 1`,
		map[string]string{"hash": hash, "project": project, "since": fmt.Sprint(since)})
	if err != nil || len(rows) == 0 {
		return core.Observation{}, false, err
	}
	return mapToObs(rows[0]), true, nil
}

func (s *Store) FindByTopicKey(topicKey, project, scope string) (core.Observation, bool, error) {
	rows, err := s.selectMaps(`SELECT * FROM observations FINAL
		WHERE topic_key = {topic:String} AND project = {project:String}
		  AND scope = {scope:String} AND deleted_at = 0 LIMIT 1`,
		map[string]string{"topic": topicKey, "project": project, "scope": scope})
	if err != nil || len(rows) == 0 {
		return core.Observation{}, false, err
	}
	return mapToObs(rows[0]), true, nil
}

// ── Decay ────────────────────────────────────────────────────────

func (s *Store) UpdateDecay(id string, strength float64, accessCount, lastAccessed int64) error {
	// State-only write: preserve the read updated_at (see updateState).
	return s.updateState(id, map[string]any{
		"strength": strength, "access_count": accessCount,
		"last_accessed": lastAccessed,
	})
}

func (s *Store) Archive(id string) error {
	return s.updateState(id, map[string]any{"archived_at": nowMs()})
}

func (s *Store) Reinforce(id string) error {
	obs, found, err := s.GetByID(id)
	if err != nil || !found {
		return err
	}
	strength := obs.Strength + 0.05
	if strength > 1 {
		strength = 1
	}
	return s.Update(id, map[string]any{
		"access_count": obs.AccessCount + 1, "last_accessed": nowMs(),
		"strength": strength, "updated_at": nowMs(),
	})
}

func (s *Store) GetWeak(threshold float64) ([]core.Observation, error) {
	rows, err := s.selectMaps(`SELECT o.* FROM observations AS o FINAL
		INNER JOIN weak_observations AS w ON o.id = w.id
		WHERE o.strength < {threshold:Float32} AND o.deleted_at = 0 AND o.archived_at = 0
		LIMIT 500`, map[string]string{"threshold": fmt.Sprintf("%g", threshold)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Observation, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapToObs(row))
	}
	return out, nil
}

func (s *Store) MarkSuperseded(obsID, beliefID string) error {
	return s.Update(obsID, map[string]any{"superseded_by": beliefID, "updated_at": nowMs()})
}

// ── Stats ────────────────────────────────────────────────────────

func (s *Store) Stats(project *string) (core.StoreStats, error) {
	where := "WHERE deleted_at = 0"
	params := map[string]string{}
	if project != nil {
		where = "WHERE project = {project:String} AND deleted_at = 0"
		params["project"] = *project
	}
	result := core.StoreStats{ByType: map[string]int64{}, ByProject: map[string]int64{}}

	totals, err := s.selectMaps("SELECT count() AS total, avg(strength) AS avg_strength FROM observations FINAL "+where, params)
	if err != nil {
		return result, err
	}
	if len(totals) > 0 {
		result.TotalObservations = toInt64(totals[0]["total"])
		result.AvgStrength = toFloat64(totals[0]["avg_strength"])
	}

	byType, err := s.selectMaps("SELECT type, count() AS n FROM observations FINAL "+where+" GROUP BY type", params)
	if err != nil {
		return result, err
	}
	for _, row := range byType {
		result.ByType[toString(row["type"])] = toInt64(row["n"])
	}

	byProject, err := s.selectMaps("SELECT project, count() AS n FROM observations FINAL "+where+" GROUP BY project", params)
	if err != nil {
		return result, err
	}
	for _, row := range byProject {
		result.ByProject[toString(row["project"])] = toInt64(row["n"])
	}

	archived, err := s.selectMaps("SELECT count() AS n FROM observations FINAL WHERE archived_at > 0 AND deleted_at = 0", nil)
	if err != nil {
		return result, err
	}
	if len(archived) > 0 {
		result.Archived = toInt64(archived[0]["n"])
	}

	sessions, err := s.selectMaps("SELECT count() AS n FROM sessions FINAL", nil)
	if err != nil {
		return result, err
	}
	if len(sessions) > 0 {
		result.TotalSessions = toInt64(sessions[0]["n"])
	}

	relations, err := s.selectMaps("SELECT count() AS n FROM relations FINAL", nil)
	if err != nil {
		return result, err
	}
	if len(relations) > 0 {
		result.TotalRelations = toInt64(relations[0]["n"])
	}
	return result, nil
}

// ── Preference patterns ─────────────────────────────────────────

func (s *Store) LogSearch(query, project string, resultTypes []string) error {
	if resultTypes == nil {
		resultTypes = []string{}
	}
	row := map[string]any{
		"id": randomID(), "query": query, "project": project,
		"result_types": resultTypes, "result_count": len(resultTypes), "created_at": nowMs(),
	}
	return s.insertRows("search_log",
		[]string{"id", "query", "project", "result_types", "result_count", "created_at"},
		[]map[string]any{row})
}

func (s *Store) GetPreferences(project string, since int64) ([]core.PreferencePattern, error) {
	rows, err := s.selectMaps(`SELECT result_types, count() AS n FROM search_log
		WHERE project = {project:String} AND created_at > {since:Int64}
		GROUP BY result_types ORDER BY n DESC LIMIT 20`,
		map[string]string{"project": project, "since": fmt.Sprint(since)})
	if err != nil {
		return nil, err
	}
	out := make([]core.PreferencePattern, 0, len(rows))
	for _, row := range rows {
		types := toStringSlice(row["result_types"])
		obsType := "discovery"
		if len(types) > 0 {
			obsType = types[0]
		}
		out = append(out, core.PreferencePattern{
			ObsType: obsType, TopicFamily: strings.Join(types, ","),
			AccessCount: toInt64(row["n"]),
		})
	}
	return out, nil
}

// ── Sessions ────────────────────────────────────────────────────

func (s *Store) SaveSession(sess core.Session) error {
	row := map[string]any{
		"id": sess.ID, "project": sess.Project,
		"agent": derefString(sess.Agent), "summary": derefString(sess.Summary),
		"goal": derefString(sess.Goal), "discoveries": derefString(sess.Discoveries),
		"accomplished": derefString(sess.Accomplished), "next_steps": derefString(sess.NextSteps),
		"files": derefString(sess.Files), "started_at": sess.StartedAt,
		"ended_at": deref64(sess.EndedAt), "last_activity": 0,
		"beliefs_formed": orDefault(sess.BeliefsFormed, "[]"),
		"episode_id":     derefString(sess.EpisodeID),
		// updated_at is the ReplacingMergeTree version column.
		"updated_at": nowMs(),
	}
	// Preserve keep-alive state: a fresh insert would otherwise reset
	// last_activity to 0 on every save.
	existing, found, err := s.selectSessionRow(sess.ID)
	if err != nil {
		return err
	}
	if found {
		row["last_activity"] = toInt64(existing["last_activity"])
	}
	return s.insertRows("sessions", sessionColumns, []map[string]any{row})
}

func (s *Store) selectSessionRow(id string) (map[string]any, bool, error) {
	rows, err := s.selectMaps("SELECT * FROM sessions FINAL WHERE id = {id:String} LIMIT 1",
		map[string]string{"id": id})
	if err != nil || len(rows) == 0 {
		return nil, false, err
	}
	return rows[0], true, nil
}

func (s *Store) UpdateSession(id string, patch map[string]any) error {
	row, found, err := s.selectSessionRow(id)
	if err != nil || !found {
		return err
	}
	applyPatch(row, patch)
	row["id"] = id
	return s.insertRows("sessions", sessionColumns, []map[string]any{row})
}

func (s *Store) GetSession(id string) (core.Session, bool, error) {
	row, found, err := s.selectSessionRow(id)
	if err != nil || !found {
		return core.Session{}, false, err
	}
	return core.Session{
		ID:            toString(row["id"]),
		Project:       toString(row["project"]),
		Agent:         strPtrOrNil(toString(row["agent"])),
		Summary:       strPtrOrNil(toString(row["summary"])),
		Goal:          strPtrOrNil(toString(row["goal"])),
		Discoveries:   strPtrOrNil(toString(row["discoveries"])),
		Accomplished:  strPtrOrNil(toString(row["accomplished"])),
		NextSteps:     strPtrOrNil(toString(row["next_steps"])),
		Files:         strPtrOrNil(toString(row["files"])),
		BeliefsFormed: orDefault(toString(row["beliefs_formed"]), "[]"),
		EpisodeID:     strPtrOrNil(toString(row["episode_id"])),
		StartedAt:     toInt64(row["started_at"]),
		EndedAt:       int64PtrOrNil(toInt64(row["ended_at"])),
	}, true, nil
}

func (s *Store) TouchSession(id string, lastActivity int64) (bool, error) {
	row, found, err := s.selectSessionRow(id)
	if err != nil || !found {
		return false, err
	}
	row["last_activity"] = lastActivity
	return true, s.insertRows("sessions", sessionColumns, []map[string]any{row})
}

// ── Relations ───────────────────────────────────────────────────

func (s *Store) SaveRelation(r core.Relation) error {
	provenance, confidence := r.Provenance, r.Confidence
	if !r.ProvSet {
		provenance = core.ProvExtracted
	}
	if !r.ConfSet {
		confidence = r.Strength
	}
	// extractor is a plain String (DEFAULT '') — JSON null is not accepted
	// by non-Nullable columns.
	extractor := ""
	if r.Extractor != nil {
		extractor = *r.Extractor
	}
	row := map[string]any{
		"source_id": r.SourceID, "target_id": r.TargetID, "type": r.Type,
		"strength": r.Strength, "evidence": r.Evidence, "created_at": r.CreatedAt,
		"updated_at": nowMs(),
		"provenance": provenance, "confidence": confidence, "extractor": extractor,
	}
	return s.insertRows("relations", relationColumns, []map[string]any{row})
}

func relationFromMap(row map[string]any) core.Relation {
	return core.Relation{
		SourceID:   toString(row["source_id"]),
		TargetID:   toString(row["target_id"]),
		Type:       toString(row["type"]),
		Strength:   toFloat64(row["strength"]),
		Evidence:   toString(row["evidence"]),
		CreatedAt:  toInt64(row["created_at"]),
		Provenance: toString(row["provenance"]),
		ProvSet:    true,
		Confidence: toFloat64(row["confidence"]),
		ConfSet:    true,
		Extractor:  strPtrOrNil(toString(row["extractor"])),
	}
}

func (s *Store) GetRelations(obsID string) ([]core.Relation, error) {
	rows, err := s.selectMaps(`SELECT * FROM relations FINAL
		WHERE source_id = {id:String} OR target_id = {id:String} ORDER BY strength DESC`,
		map[string]string{"id": obsID})
	if err != nil {
		return nil, err
	}
	out := make([]core.Relation, 0, len(rows))
	for _, row := range rows {
		out = append(out, relationFromMap(row))
	}
	return out, nil
}

func (s *Store) UpdateRelationStrength(sourceID, targetID string, strength float64) error {
	rows, err := s.selectMaps(`SELECT * FROM relations FINAL
		WHERE source_id = {s:String} AND target_id = {t:String} LIMIT 1`,
		map[string]string{"s": sourceID, "t": targetID})
	if err != nil || len(rows) == 0 {
		return err
	}
	row := rows[0]
	row["strength"] = strength
	row["created_at"] = nowMs()
	return s.insertRows("relations", relationColumns, []map[string]any{row})
}

func (s *Store) FindRelation(sourceID, targetID, typ string) (core.Relation, bool, error) {
	rows, err := s.selectMaps(`SELECT * FROM relations FINAL
		WHERE source_id = {s:String} AND target_id = {t:String} AND type = {type:String} LIMIT 1`,
		map[string]string{"s": sourceID, "t": targetID, "type": typ})
	if err != nil || len(rows) == 0 {
		return core.Relation{}, false, err
	}
	return relationFromMap(rows[0]), true, nil
}

func (s *Store) DeleteRelation(sourceID, targetID, typ string) error {
	return s.exec(`DELETE FROM relations
		WHERE source_id = {s:String} AND target_id = {t:String} AND type = {type:String}`,
		map[string]string{"s": sourceID, "t": targetID, "type": typ})
}

func (s *Store) FindRelationsBetween(sourceID, targetID string) ([]core.Relation, error) {
	rows, err := s.selectMaps(`SELECT * FROM relations FINAL
		WHERE (source_id = {s:String} AND target_id = {t:String})
		   OR (source_id = {t:String} AND target_id = {s:String})`,
		map[string]string{"s": sourceID, "t": targetID})
	if err != nil {
		return nil, err
	}
	out := make([]core.Relation, 0, len(rows))
	for _, row := range rows {
		out = append(out, relationFromMap(row))
	}
	return out, nil
}

// ── Beliefs ─────────────────────────────────────────────────────

func (s *Store) SaveBelief(b core.Belief) error {
	evidence, err := marshalJSONArray(b.EvidenceIDs)
	if err != nil {
		return err
	}
	contradicted, err := marshalJSONArray(b.ContradictedBy)
	if err != nil {
		return err
	}
	pinned := 0
	if b.Pinned {
		pinned = 1
	}
	row := map[string]any{
		"id": b.ID, "project": b.Project, "statement": b.Statement,
		"confidence": b.Confidence, "evidence_ids": evidence,
		"contradicted_by": contradicted, "pinned": pinned,
		"created_at": b.CreatedAt, "updated_at": b.UpdatedAt,
		"deleted_at": derefInt64(b.DeletedAt),
	}
	return s.insertRows("beliefs", beliefColumns, []map[string]any{row})
}

func beliefFromMap(row map[string]any) core.Belief {
	var evidence, contradicted []string
	_ = unmarshalStringArray(toString(row["evidence_ids"]), &evidence)
	_ = unmarshalStringArray(toString(row["contradicted_by"]), &contradicted)
	if evidence == nil {
		evidence = []string{}
	}
	if contradicted == nil {
		contradicted = []string{}
	}
	return core.Belief{
		ID:             toString(row["id"]),
		Project:        toString(row["project"]),
		Statement:      toString(row["statement"]),
		Confidence:     toFloat64(row["confidence"]),
		EvidenceIDs:    evidence,
		ContradictedBy: contradicted,
		Pinned:         toInt64(row["pinned"]) != 0,
		CreatedAt:      toInt64(row["created_at"]),
		UpdatedAt:      toInt64(row["updated_at"]),
		DeletedAt:      int64PtrOrNil(toInt64(row["deleted_at"])),
	}
}

func (s *Store) UpdateBelief(id string, patch map[string]any) error {
	rows, err := s.selectMaps("SELECT * FROM beliefs FINAL WHERE id = {id:String} LIMIT 1",
		map[string]string{"id": id})
	if err != nil || len(rows) == 0 {
		return err
	}
	row := rows[0]
	applyPatch(row, patch)
	row["id"] = id
	if _, ok := patch["updated_at"]; !ok {
		row["updated_at"] = nowMs()
	}
	return s.insertRows("beliefs", beliefColumns, []map[string]any{row})
}

func (s *Store) GetBelief(id string) (core.Belief, bool, error) {
	rows, err := s.selectMaps("SELECT * FROM beliefs FINAL WHERE id = {id:String} LIMIT 1",
		map[string]string{"id": id})
	if err != nil || len(rows) == 0 {
		return core.Belief{}, false, err
	}
	return beliefFromMap(rows[0]), true, nil
}

func (s *Store) ListBeliefs(project string, minConfidence float64) ([]core.Belief, error) {
	rows, err := s.selectMaps(`SELECT * FROM beliefs FINAL
		WHERE project = {project:String} AND confidence >= {min:Float32} AND deleted_at = 0
		ORDER BY confidence DESC`,
		map[string]string{"project": project, "min": fmt.Sprintf("%g", minConfidence)})
	if err != nil {
		return nil, err
	}
	out := make([]core.Belief, 0, len(rows))
	for _, row := range rows {
		out = append(out, beliefFromMap(row))
	}
	return out, nil
}

func (s *Store) DeleteBelief(id string) error {
	return s.UpdateBelief(id, map[string]any{"deleted_at": nowMs(), "updated_at": nowMs()})
}

// ── Raw ─────────────────────────────────────────────────────────

func (s *Store) ExecRaw(query string, args ...any) error {
	if len(args) > 0 {
		return fmt.Errorf("clickhouse: ExecRaw does not support positional args")
	}
	return s.exec(query, nil)
}

// ── small utilities ─────────────────────────────────────────────

func marshalJSONArray(values []string) (string, error) {
	if values == nil {
		values = []string{}
	}
	b, err := json.Marshal(values)
	return string(b), err
}

func unmarshalStringArray(raw string, out *[]string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return json.Unmarshal([]byte(raw), out)
}

// toStringSlice — Array(String) columns come back from JSONEachRow as
// []any; String columns holding JSON come back as string.
func toStringSlice(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			out = append(out, toString(item))
		}
		return out
	case string:
		var out []string
		if err := unmarshalStringArray(x, &out); err == nil {
			return out
		}
		if x != "" {
			return []string{x}
		}
	}
	return nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func deref64(v *int64) int64 { return derefInt64(v) }

// randomID — search_log row ids (Go SQLite store uses the same shape).
func randomID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 20)
	for i := range b {
		b[i] = alphabet[rand.Intn(len(alphabet))]
	}
	return string(b)
}

func joinComma(parts []string) string { return strings.Join(parts, ", ") }
