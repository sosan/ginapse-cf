//go:build duckdb

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	core "ginapse-go/internal/core"
)

// TestDuckDBRuntimeEndToEnd — embedded DuckDB backend with the local hash
// embedder: one file serves store + vectors.
func TestDuckDBRuntimeEndToEnd(t *testing.T) {
	t.Setenv("DUCKDB_PATH", filepath.Join(t.TempDir(), "e2e.duckdb"))
	t.Setenv("GINAPSE_EMBEDDER", "hash")
	t.Setenv("TEI_URL", "")
	t.Setenv("GINAPSE_TEI_URL", "")

	rt, err := buildRuntimeFor("duckdb")
	if err != nil {
		t.Fatal(err)
	}
	defer rt.close()
	if rt.sqlite != nil {
		t.Fatal("duckdb runtime must not expose a SQLite store")
	}

	project := "e2e-duckdb"
	saved, err := rt.core.MemSave(core.MemSaveInput{
		Title:   "DuckDB wiring",
		Type:    core.ObsLearning,
		Content: "DuckDB stores rows and DOUBLE[] vectors in one file",
		Scope:   "project",
		Project: project,
		Privacy: core.PrivacyPublic,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		schedWait(rt.sched)
		_ = rt.core.Store().Delete(saved.ID, true)
		_ = rt.core.Vectors().Delete([]string{saved.ID})
	}()

	schedWait(rt.sched) // let the async embedding land before querying
	if _, found, err := rt.core.Store().GetByID(saved.ID); err != nil || !found {
		t.Fatalf("GetByID found=%v, err=%v", found, err)
	}
	fts, err := rt.core.Store().Search("DuckDB", core.SearchOpts{Project: new(project), Limit: 10})
	if err != nil || len(fts) == 0 || fts[0].Obs.ID != saved.ID {
		t.Fatalf("DuckDB LIKE search = %+v, err=%v", fts, err)
	}

	emb, err := rt.core.Embedder().Embed(&fts[0].Obs)
	if err != nil {
		t.Fatal(err)
	}
	matches, err := rt.core.Vectors().Query(emb.Drawer, "drawer", 5, 0, false)
	if err != nil || len(matches) == 0 || matches[0].ID != saved.ID {
		t.Fatalf("DuckDB vector query = %+v, err=%v", matches, err)
	}
	if matches[0].Score < 0.99 {
		t.Fatalf("identical vector scored %v, want ~1", matches[0].Score)
	}
	if _, err := rt.core.MemSearch(core.MemSearchInput{Query: "DuckDB vectors", Project: new(project), Limit: 5}); err != nil {
		t.Fatalf("MemSearch: %v", err)
	}
}

// fakeTEIServer — minimal TEI /info + /embed for the duckdb-tei e2e test.
func fakeTEIServer(t *testing.T, dims int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/info":
			_ = json.NewEncoder(w).Encode(map[string]string{"model_id": "fake-tei", "version": "0.0"})
		case "/embed":
			var body struct {
				Inputs    []string `json:"inputs"`
				Normalize bool     `json:"normalize"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Normalize {
				http.Error(w, "normalize must be true", http.StatusBadRequest)
				return
			}
			out := make([][]float64, len(body.Inputs))
			for i := range out {
				vec := make([]float64, dims)
				for j := range vec {
					vec[j] = float64(i+1) / float64(dims)
				}
				out[i] = vec
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestDuckDBTEIRuntimeEndToEnd — duckdb-tei backend against a fake TEI server:
// 8-dim embeddings land in the DOUBLE[] vector table (any dims accepted).
func TestDuckDBTEIRuntimeEndToEnd(t *testing.T) {
	tei := fakeTEIServer(t, 8)
	t.Setenv("DUCKDB_PATH", filepath.Join(t.TempDir(), "e2e-tei.duckdb"))
	t.Setenv("TEI_URL", tei.URL)
	t.Setenv("TEI_MODEL", "fake-tei")
	t.Setenv("TEI_DIMS", "8")

	rt, err := buildRuntimeFor("duckdb-tei")
	if err != nil {
		t.Fatal(err)
	}
	defer rt.close()

	project := "e2e-duckdb-tei"
	saved, err := rt.core.MemSave(core.MemSaveInput{
		Title:   "DuckDB TEI wiring",
		Type:    core.ObsLearning,
		Content: "TEI embeds, DuckDB stores the vectors",
		Scope:   "project",
		Project: project,
		Privacy: core.PrivacyPublic,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		schedWait(rt.sched)
		_ = rt.core.Store().Delete(saved.ID, true)
		_ = rt.core.Vectors().Delete([]string{saved.ID})
	}()

	schedWait(rt.sched)
	emb, err := rt.core.Embedder().Embed(&core.Observation{ID: saved.ID, Title: "x", Content: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(emb.Drawer) != 8 {
		t.Fatalf("TEI embedding dims = %d, want 8", len(emb.Drawer))
	}
	matches, err := rt.core.Vectors().Query(emb.Drawer, "drawer", 5, 0, false)
	if err != nil || len(matches) == 0 || matches[0].ID != saved.ID {
		t.Fatalf("DuckDB+TEI vector query = %+v, err=%v", matches, err)
	}
}

// TestDuckDBTEIFailsFastWithoutServer — duckdb-tei must fail fast when TEI is
// unreachable.
func TestDuckDBTEIFailsFastWithoutServer(t *testing.T) {
	t.Setenv("DUCKDB_PATH", filepath.Join(t.TempDir(), "x.duckdb"))
	t.Setenv("TEI_URL", "http://127.0.0.1:1")
	if _, err := buildRuntimeFor("duckdb-tei"); err == nil {
		t.Fatal("duckdb-tei without reachable TEI must fail")
	}
	_ = os.Getenv("DUCKDB_PATH")
}
