package store

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ginapse-go/internal/core"
)

func TestPGEmptyAsNull(t *testing.T) {
	if got := pgEmptyAsNull(nil); got != nil {
		t.Fatalf("pgEmptyAsNull(nil) = %#v, want nil", got)
	}
	empty := ""
	if got := pgEmptyAsNull(&empty); got != nil {
		t.Fatalf("pgEmptyAsNull(\"\") = %#v, want nil (topic_key '' must become NULL)", got)
	}
	k := "k1"
	if got := pgEmptyAsNull(&k); got != "k1" {
		t.Fatalf("pgEmptyAsNull(\"k1\") = %#v", got)
	}
}

func TestPGPatch(t *testing.T) {
	query, args, err := pgPatch("observations", "id", "obs-1", map[string]any{
		"title": "updated", "strength": 0.75, "id": "ignored",
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	want := "UPDATE observations SET strength = $2, title = $3 WHERE id = $1"
	if query != want {
		t.Fatalf("query = %q, want %q", query, want)
	}
	if len(args) != 3 || args[0] != "obs-1" || args[1] != 0.75 || args[2] != "updated" {
		t.Fatalf("args = %#v", args)
	}
}

func TestPGPatchRejectsInvalidColumn(t *testing.T) {
	for _, key := range []string{"title; DROP TABLE observations", "bad-name", ""} {
		if _, _, err := pgPatch("observations", "id", "obs-1", map[string]any{key: "x"}, true); err == nil {
			t.Errorf("pgPatch accepted invalid column %q", key)
		}
	}
}

func TestValidPGIdentifier(t *testing.T) {
	for _, key := range []string{"id", "last_activity", "_private", "column2"} {
		if !validPGIdentifier(key) {
			t.Errorf("validPGIdentifier(%q) = false", key)
		}
	}
	for _, key := range []string{"", "2column", "bad-name", "a.b", "title;drop"} {
		if validPGIdentifier(key) {
			t.Errorf("validPGIdentifier(%q) = true", key)
		}
	}
}

// Set GINAPSE_TEST_PG_URL to a disposable PostgreSQL database to exercise the
// full adapter against the repository's actual migrations. The test uses and
// drops a uniquely named schema, leaving other schemas untouched.
func TestPostgresStoreContract(t *testing.T) {
	dsn := os.Getenv("GINAPSE_TEST_PG_URL")
	if dsn == "" {
		t.Skip("set GINAPSE_TEST_PG_URL to run PostgreSQL integration tests")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	schema := fmt.Sprintf("ginapse_test_%d", time.Now().UnixNano())
	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec("SET search_path TO " + schema + ", public"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("SET search_path TO public")
		_, _ = db.Exec("DROP SCHEMA " + schema + " CASCADE")
		_ = db.Close()
	})

	migrations := []string{
		"001_init_pg.sql", "002_v0.3_pg.sql",
		"005_v0.5_edge_provenance_pg.sql", "006_v0.6_session_keepalive_pg.sql",
	}
	for _, migration := range migrations {
		path := filepath.Join("..", "..", "..", "migrations", "other-engines", migration)
		contents, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read migration %s: %v", migration, err)
		}
		if _, err := db.Exec(string(contents)); err != nil {
			t.Fatalf("apply migration %s: %v", migration, err)
		}
	}
	st := &PostgresStore{db: db}

	now := time.Now().UnixMilli()
	observation := core.Observation{
		ID: "pg-obs-1", Title: "Postgres adapter", Type: core.ObsLearning,
		Content: "The quick brown fox jumps over the lazy dog", Scope: "project",
		Project: "pg-test", SessionID: "pg-session", Privacy: "public", ContentHash: "pg-hash-1",
		Strength: 0.4, AccessCount: 0, LastAccessed: now, Saliency: 0.2,
		EvidenceCount: 1, CreatedAt: now, UpdatedAt: now,
	}
	if result, err := st.Save(observation); err != nil || result.ID != observation.ID || result.Status != "saved" {
		t.Fatalf("Save = %+v, %v", result, err)
	}
	second := observation
	second.ID, second.Title, second.Content, second.ContentHash = "pg-obs-2", "Other memory", "Postgres memory two", "pg-hash-2"
	second.Strength, second.Saliency = 0.8, 0.5 // not a GetWeak candidate
	second.CreatedAt++
	if _, err := st.Save(second); err != nil {
		t.Fatalf("Save second: %v", err)
	}

	got, found, err := st.GetByID(observation.ID)
	if err != nil || !found || got.Content != observation.Content {
		t.Fatalf("GetByID = %+v, found=%v, err=%v", got, found, err)
	}
	// REAL columns round-trip through float32; TS reads the same values back.
	if diff := math.Abs(got.Saliency - observation.Saliency); diff > 1e-6 {
		t.Fatalf("Saliency = %v, want %v (±1e-6)", got.Saliency, observation.Saliency)
	}
	if err := st.Update(observation.ID, map[string]any{"title": "Updated memory", "strength": 0.35}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	results, err := st.Search("fox", core.SearchOpts{Project: new("pg-test"), Limit: 10})
	if err != nil || len(results) != 1 || results[0].Obs.ID != observation.ID || results[0].Score <= 0 {
		t.Fatalf("Search = %+v, err=%v", results, err)
	}
	if all, err := st.Search("*", core.SearchOpts{Project: new("pg-test"), Limit: 10}); err != nil || len(all) != 2 {
		t.Fatalf("Search wildcard returned %d results, err=%v", len(all), err)
	}
	if rows, err := st.Timeline("pg-session"); err != nil || len(rows) != 2 {
		t.Fatalf("Timeline returned %d rows, err=%v", len(rows), err)
	}
	if rows, err := st.GetObsByRoom("room-a", "pg-test", 10); err != nil || len(rows) != 0 {
		t.Fatalf("GetObsByRoom returned %d rows, err=%v", len(rows), err)
	}
	if _, found, err := st.FindByHash("pg-hash-1", "pg-test", now-1000); err != nil || !found {
		t.Fatalf("FindByHash found=%v, err=%v", found, err)
	}
	if _, found, err := st.FindByTopicKey("topic-a", "pg-test", "project"); err != nil || found {
		t.Fatalf("FindByTopicKey found=%v, err=%v", found, err)
	}
	if rows, err := st.GetByTimeRange("pg-test", now-1000, now+1000); err != nil || len(rows) != 2 {
		t.Fatalf("GetByTimeRange returned %d rows, err=%v", len(rows), err)
	}

	session := core.Session{ID: "pg-session", Project: "pg-test", StartedAt: now, BeliefsFormed: "[]"}
	if err := st.SaveSession(session); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	gotSession, found, err := st.GetSession(session.ID)
	if err != nil || !found || gotSession.Project != session.Project || gotSession.BeliefsFormed != "[]" {
		t.Fatalf("GetSession = %+v, found=%v, err=%v", gotSession, found, err)
	}
	if err := st.UpdateSession(session.ID, map[string]any{"summary": "test session"}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	if touched, err := st.TouchSession(session.ID, now+1); err != nil || !touched {
		t.Fatalf("TouchSession = %v, err=%v", touched, err)
	}

	relation := core.Relation{SourceID: observation.ID, TargetID: second.ID, Type: "related", Strength: 0.8, Evidence: "test", CreatedAt: now}
	if err := st.SaveRelation(relation); err != nil {
		t.Fatalf("SaveRelation: %v", err)
	}
	if rows, err := st.GetRelations(observation.ID); err != nil || len(rows) != 1 || rows[0].Provenance != core.ProvExtracted {
		t.Fatalf("GetRelations = %+v, err=%v", rows, err)
	}
	if _, found, err := st.FindRelation(relation.SourceID, relation.TargetID, relation.Type); err != nil || !found {
		t.Fatalf("FindRelation found=%v, err=%v", found, err)
	}
	if rows, err := st.FindRelationsBetween(relation.SourceID, relation.TargetID); err != nil || len(rows) != 1 {
		t.Fatalf("FindRelationsBetween returned %d rows, err=%v", len(rows), err)
	}
	if err := st.UpdateRelationStrength(relation.SourceID, relation.TargetID, 0.6); err != nil {
		t.Fatalf("UpdateRelationStrength: %v", err)
	}
	if err := st.DeleteRelation(relation.SourceID, relation.TargetID, relation.Type); err != nil {
		t.Fatalf("DeleteRelation: %v", err)
	}

	belief := core.Belief{ID: "pg-belief-1", Project: "pg-test", Statement: "A test belief", Confidence: 0.9,
		EvidenceIDs: []string{observation.ID}, ContradictedBy: []string{}, CreatedAt: now, UpdatedAt: now}
	if err := st.SaveBelief(belief); err != nil {
		t.Fatalf("SaveBelief: %v", err)
	}
	if got, found, err := st.GetBelief(belief.ID); err != nil || !found || len(got.EvidenceIDs) != 1 {
		t.Fatalf("GetBelief = %+v, found=%v, err=%v", got, found, err)
	}
	if rows, err := st.ListBeliefs("pg-test", 0.5); err != nil || len(rows) != 1 {
		t.Fatalf("ListBeliefs returned %d rows, err=%v", len(rows), err)
	}
	if err := st.UpdateBelief(belief.ID, map[string]any{"evidence_ids": []string{observation.ID, second.ID}}); err != nil {
		t.Fatalf("UpdateBelief: %v", err)
	}
	if err := st.DeleteBelief(belief.ID); err != nil {
		t.Fatalf("DeleteBelief: %v", err)
	}

	if err := st.LogSearch("fox", "pg-test", []string{core.ObsLearning}); err != nil {
		t.Fatalf("LogSearch: %v", err)
	}
	if rows, err := st.GetPreferences("pg-test", now-1000); err != nil || len(rows) != 1 || rows[0].ObsType != core.ObsLearning {
		t.Fatalf("GetPreferences = %+v, err=%v", rows, err)
	}
	if err := st.MarkSuperseded(second.ID, belief.ID); err != nil {
		t.Fatalf("MarkSuperseded: %v", err)
	}
	if err := st.UpdateDecay(observation.ID, 0.3, 1, now+2); err != nil {
		t.Fatalf("UpdateDecay: %v", err)
	}
	if err := st.Reinforce(observation.ID); err != nil {
		t.Fatalf("Reinforce: %v", err)
	}
	if rows, err := st.GetWeak(0.5); err != nil || len(rows) != 1 {
		t.Fatalf("GetWeak returned %d rows, err=%v", len(rows), err)
	}
	if err := st.Archive(observation.ID); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	stats, err := st.Stats(nil)
	if err != nil || stats.TotalObservations != 2 || stats.TotalSessions != 1 || stats.TotalRelations != 0 {
		t.Fatalf("Stats = %+v, err=%v", stats, err)
	}
	if err := st.ExecRaw("UPDATE observations SET title=$1 WHERE id=$2", "Raw update", second.ID); err != nil {
		t.Fatalf("ExecRaw: %v", err)
	}

	// Soft delete: the row stays (deleted_at set) — GetByID has no deleted_at
	// filter, matching TS getById; list queries filter it out.
	if err := st.Delete(second.ID, false); err != nil {
		t.Fatalf("Delete soft: %v", err)
	}
	if _, found, err := st.GetByID(second.ID); err != nil || !found {
		t.Fatalf("GetByID after soft delete found=%v, err=%v", found, err)
	}
	if rows, err := st.GetAll("pg-test", 10); err != nil || len(rows) != 1 {
		t.Fatalf("GetAll after soft delete returned %d rows, err=%v", len(rows), err)
	}
	if err := st.Delete(second.ID, true); err != nil {
		t.Fatalf("Delete hard: %v", err)
	}
	if _, found, err := st.GetByID(second.ID); err != nil || found {
		t.Fatalf("GetByID after hard delete found=%v, err=%v", found, err)
	}
	if !strings.Contains(results[0].Excerpt, "fox") {
		t.Fatalf("unexpected excerpt %q", results[0].Excerpt)
	}
}
