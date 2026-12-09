package store

import (
	"testing"

	core "ginapse-go/internal/core"
)

// Fase 12: filtros por metadatos (room/agent/topic_key) en SearchOpts.
func TestSearchMetadataFilters(t *testing.T) {
	t.Setenv("GINAPSE_FIXTURE", "")
	st, err := Open(t.TempDir()+"/test.db", SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := timeNow()
	room := "backend"
	agent := "codex"
	topic := "auth"
	mk := func(id, title, content string, mutate func(*core.Observation)) {
		o := core.Observation{
			ID: id, Title: title, Type: "discovery", Content: content,
			Project: "demo", Scope: "project", Privacy: "local",
			ContentHash: "h" + id, Strength: 1, CreatedAt: now, UpdatedAt: now,
		}
		if mutate != nil {
			mutate(&o)
		}
		if _, err := st.Save(o); err != nil {
			t.Fatal(err)
		}
	}
	mk("a1", "auth login flow", "login with oauth", func(o *core.Observation) {
		o.Room = &room
		o.Agent = &agent
		o.TopicKey = &topic
	})
	mk("a2", "auth logout", "logout clears cookie", func(o *core.Observation) { o.Room = &room })
	mk("a3", "db indexes", "index on user_id", nil)

	str := func(s string) *string { return &s }

	// sin filtros: 3
	res, err := st.Search("*", core.SearchOpts{Limit: 10})
	if err != nil || len(res) != 3 {
		t.Fatalf("sin filtros: res=%d err=%v", len(res), err)
	}
	// room=backend: 2
	res, err = st.Search("*", core.SearchOpts{Limit: 10, Room: str("backend")})
	if err != nil || len(res) != 2 {
		t.Fatalf("room=backend: res=%d err=%v", len(res), err)
	}
	// room+agent: 1
	res, err = st.Search("*", core.SearchOpts{Limit: 10, Room: str("backend"), Agent: str("codex")})
	if err != nil || len(res) != 1 || res[0].Obs.ID != "a1" {
		t.Fatalf("room+agent: res=%d err=%v", len(res), err)
	}
	// topic_key: 1
	res, err = st.Search("*", core.SearchOpts{Limit: 10, TopicKey: str("auth")})
	if err != nil || len(res) != 1 || res[0].Obs.ID != "a1" {
		t.Fatalf("topic: res=%d err=%v", len(res), err)
	}
	// filtro que no existe: 0
	res, err = st.Search("*", core.SearchOpts{Limit: 10, Room: str("nope")})
	if err != nil || len(res) != 0 {
		t.Fatalf("room=nope: res=%d err=%v", len(res), err)
	}
	// FTS con filtro: "auth" matchea a1 y a2, room=backend deja 2; agent filtra a 1
	res, err = st.Search("auth", core.SearchOpts{Limit: 10, Agent: str("codex")})
	if err != nil || len(res) != 1 || res[0].Obs.ID != "a1" {
		t.Fatalf("fts+agent: res=%d err=%v", len(res), err)
	}
}
