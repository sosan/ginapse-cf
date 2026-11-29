package clickhouse

import (
	"os"
	"testing"

	"ginapse-go/internal/core"
)

// Integration test — requires a disposable ClickHouse with the migrations
// applied. Set GINAPSE_TEST_CH_URL (e.g. http://localhost:8123) and,
// optionally, GINAPSE_TEST_CH_USER / GINAPSE_TEST_CH_PASSWORD.
//
//	docker compose -f docker/docker-compose.clickhouse-tei.yml up -d clickhouse
//	GINAPSE_TEST_CH_URL=http://localhost:8123 \
//	GINAPSE_TEST_CH_USER=ginapse GINAPSE_TEST_CH_PASSWORD=changeme \
//	  go test ./internal/clickhouse -run Integration -v
//
// Vectors are deterministic 768-dim arrays: TEI itself is covered by the
// embedder's own tests and does not need to run here.
func TestClickHouseIntegration(t *testing.T) {
	url := os.Getenv("GINAPSE_TEST_CH_URL")
	if url == "" {
		t.Skip("set GINAPSE_TEST_CH_URL to run the ClickHouse integration test")
	}
	user := os.Getenv("GINAPSE_TEST_CH_USER")
	if user == "" {
		user = "default"
	}
	s, err := Open(Config{
		URL: url, Database: envOr("GINAPSE_TEST_CH_DB", "ginapse"),
		User: user, Password: os.Getenv("GINAPSE_TEST_CH_PASSWORD"),
		VectorDims: 768,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	obs := core.Observation{
		ID: "ch-int-1", Title: "ClickHouse adapter", Type: core.ObsLearning,
		Content: "ClickHouse stores and searches observations", Scope: "project",
		Project: "ch-integration", SessionID: "ch-sess", Privacy: "public",
		ContentHash: "ch-hash-1", Strength: 0.4, Saliency: 0.2,
		EvidenceCount: 1, LastAccessed: 1, CreatedAt: 1000, UpdatedAt: 1000,
	}
	t.Cleanup(func() {
		_ = s.exec("DELETE FROM observations WHERE id = {id:String}", map[string]string{"id": obs.ID})
		_ = s.deleteVectors([]string{obs.ID})
	})
	if result, err := s.Save(obs); err != nil || result.Status != "saved" {
		t.Fatalf("Save = %+v, %v", result, err)
	}

	got, found, err := s.GetByID(obs.ID)
	if err != nil || !found {
		t.Fatalf("GetByID found=%v err=%v", found, err)
	}
	if got.Title != obs.Title || got.Project != obs.Project || got.Saliency != 0.2 {
		t.Fatalf("GetByID = %+v", got)
	}

	if err := s.Update(obs.ID, map[string]any{"title": "Updated title", "strength": 0.35}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, _, err = s.GetByID(obs.ID)
	if err != nil || got.Title != "Updated title" || got.Content != obs.Content {
		t.Fatalf("after Update = %+v, %v", got, err)
	}

	results, err := s.Search("ClickHouse", core.SearchOpts{Project: new("ch-integration"), Limit: 10})
	if err != nil || len(results) == 0 || results[0].Obs.ID != obs.ID {
		t.Fatalf("Search = %+v, %v", results, err)
	}

	// Vectors: 768 dims, identical query should score ~1.
	vector := make([]float64, 768)
	for i := range vector {
		vector[i] = float64(i%7) / 7.0
	}
	if err := s.insertVector(obs.ID, core.EmbeddingMap{Root: vector, Wing: vector, Room: vector, Drawer: vector}); err != nil {
		t.Fatalf("insertVector: %v", err)
	}
	matches, err := s.queryVector(vector, "drawer", 5, 0, false)
	if err != nil || len(matches) == 0 || matches[0].ID != obs.ID {
		t.Fatalf("queryVector = %+v, %v", matches, err)
	}
	if matches[0].Score < 0.99 {
		t.Fatalf("identical vector scored %v", matches[0].Score)
	}

	// Beliefs (compatibility table created by EnsureSchema).
	belief := core.Belief{
		ID: "ch-belief-1", Project: "ch-integration", Statement: "CH works",
		Confidence: 0.9, EvidenceIDs: []string{obs.ID}, ContradictedBy: []string{},
		CreatedAt: 1, UpdatedAt: 1,
	}
	if err := s.SaveBelief(belief); err != nil {
		t.Fatalf("SaveBelief: %v", err)
	}
	t.Cleanup(func() { _ = s.exec("DELETE FROM beliefs WHERE id = {id:String}", map[string]string{"id": belief.ID}) })
	if stored, found, err := s.GetBelief(belief.ID); err != nil || !found || len(stored.EvidenceIDs) != 1 {
		t.Fatalf("GetBelief = %+v found=%v err=%v", stored, found, err)
	}

	// Relations.
	second := obs
	second.ID = "ch-int-2"
	t.Cleanup(func() {
		_ = s.exec("DELETE FROM observations WHERE id = {id:String}", map[string]string{"id": second.ID})
	})
	if _, err := s.Save(second); err != nil {
		t.Fatal(err)
	}
	relation := core.Relation{SourceID: obs.ID, TargetID: second.ID, Type: "related", Strength: 0.8, Evidence: "test", CreatedAt: 1}
	if err := s.SaveRelation(relation); err != nil {
		t.Fatalf("SaveRelation: %v", err)
	}
	if rows, err := s.GetRelations(obs.ID); err != nil || len(rows) != 1 || rows[0].Provenance != core.ProvExtracted {
		t.Fatalf("GetRelations = %+v, %v", rows, err)
	}

	// Sessions.
	session := core.Session{ID: "ch-sess", Project: "ch-integration", StartedAt: 1, BeliefsFormed: "[]"}
	if err := s.SaveSession(session); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	t.Cleanup(func() { _ = s.exec("DELETE FROM sessions WHERE id = {id:String}", map[string]string{"id": session.ID}) })
	if touched, err := s.TouchSession(session.ID, 42); err != nil || !touched {
		t.Fatalf("TouchSession = %v, %v", touched, err)
	}
	if stored, found, err := s.GetSession(session.ID); err != nil || !found {
		t.Fatalf("GetSession = %+v found=%v err=%v", stored, found, err)
	}

	// Decay views.
	if err := s.Archive(second.ID); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	if rows, err := s.GetWeak(0.5); err != nil {
		t.Fatalf("GetWeak: %v", err)
	} else {
		for _, row := range rows {
			if row.ID == obs.ID && row.Strength >= 0.5 {
				t.Fatalf("weak row above threshold: %+v", row)
			}
		}
	}

	stats, err := s.Stats(new("ch-integration"))
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.TotalObservations < 2 || stats.TotalSessions < 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
