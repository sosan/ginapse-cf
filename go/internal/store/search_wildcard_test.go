package store

import (
	"testing"

	core "ginapse-go/internal/core"
)

func seedTestDB(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir()+"/test.db", SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatal(err)
	}
	now := timeNow()
	for i, title := range []string{"first obs", "second obs", "third obs"} {
		if _, err := st.Save(core.Observation{
			ID: "obs-" + title, Title: title, Type: "discovery",
			Content: "content of " + title, Project: "demo", Scope: "project",
			Privacy: "local", ContentHash: "h" + title, Strength: 1, CreatedAt: now + int64(i), UpdatedAt: now + int64(i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

// Production: "*" is TS's intended "match all" — FTS5 rejects a leading '*'
// ("unknown special query"), so prod returns every row matching the filters,
// most recent first, excerpt from buildExcerpt.
func TestSearchWildcardProd(t *testing.T) {
	t.Setenv("GINAPSE_FIXTURE", "")
	st := seedTestDB(t)
	res, err := st.Search("*", core.SearchOpts{Limit: 10})
	if err != nil {
		t.Fatalf("prod wildcard search failed: %v", err)
	}
	if len(res) != 3 {
		t.Fatalf("got %d results, want 3", len(res))
	}
	// most recent first
	if res[0].Obs.ID != "obs-third obs" {
		t.Fatalf("order wrong: first = %s", res[0].Obs.ID)
	}
	if res[0].Score != 1 {
		t.Fatalf("score = %v, want 1 (rank 0)", res[0].Score)
	}
	if res[0].Excerpt == "" {
		t.Fatal("empty excerpt")
	}
}

// Fixture mode keeps the TS bug: MATCH '*' → "unknown special query".
func TestSearchWildcardFixtureMode(t *testing.T) {
	t.Setenv("GINAPSE_FIXTURE", "1")
	st := seedTestDB(t)
	_, err := st.Search("*", core.SearchOpts{Limit: 10})
	if err == nil {
		t.Fatal("fixture mode must keep the FTS5 special-query error")
	}
	if got := err.Error(); got != "SqliteError: unknown special query: " {
		t.Fatalf("error = %q", got)
	}
}

// Normal (quoted) queries behave identically in both modes.
func TestSearchQuotedQuery(t *testing.T) {
	for _, mode := range []string{"", "1"} {
		t.Setenv("GINAPSE_FIXTURE", mode)
		st := seedTestDB(t)
		res, err := st.Search("first obs", core.SearchOpts{Limit: 10})
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		if len(res) != 1 || res[0].Obs.ID != "obs-first obs" {
			t.Fatalf("mode %q: results = %d", mode, len(res))
		}
	}
}
