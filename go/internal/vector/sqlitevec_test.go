package vector

import (
	"math/rand"
	"path/filepath"
	"testing"

	core "ginapse-go/internal/core"
)

func randomEmbedding(rng *rand.Rand, dims int) core.EmbeddingMap {
	mk := func() []float64 {
		v := make([]float64, dims)
		for i := range v {
			v[i] = rng.NormFloat64()
		}
		return v
	}
	return core.EmbeddingMap{Root: mk(), Wing: mk(), Room: mk(), Drawer: mk()}
}

// TestSQLiteVecCRUD — insert/query/delete round trip on a real SQLite file.
func TestSQLiteVecCRUD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vectors.db")
	sv, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}

	rng := rand.New(rand.NewSource(1))
	const n = 300
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		ids[i] = "obs-" + itoa(i)
		if err := sv.Insert(ids[i], randomEmbedding(rng, 384)); err != nil {
			t.Fatal(err)
		}
	}
	if sv.Len() != n*4 { // 4 levels
		t.Fatalf("Len = %d, want %d", sv.Len(), n*4)
	}

	// Query the drawer level with one of the stored vectors → itself first.
	self := sv.idx[levelKey{"drawer", 384}].nodes[ids[0]].vec
	q := make([]float64, 384)
	for i, x := range self {
		q[i] = float64(x)
	}
	res, err := sv.Query(q, "drawer", 5, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) == 0 || res[0].ID != ids[0] || res[0].Score < 0.9999 {
		t.Fatalf("self-query failed: %+v", res[:1])
	}

	// Threshold filters.
	resT, err := sv.Query(q, "drawer", 5, 0.9999, true)
	if err != nil || len(resT) != 1 {
		t.Fatalf("threshold query: %v %v", err, resT)
	}

	// Delete removes from index and table.
	if err := sv.Delete([]string{ids[0]}); err != nil {
		t.Fatal(err)
	}
	if sv.Len() != (n-1)*4 {
		t.Fatalf("Len after delete = %d", sv.Len())
	}

	// Persistence: reopen → same count, queries still work.
	if err := sv.Close(); err != nil {
		t.Fatal(err)
	}
	sv2, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sv2.Close()
	if sv2.Len() != (n-1)*4 {
		t.Fatalf("Len after reopen = %d, want %d", sv2.Len(), (n-1)*4)
	}
}

// TestSQLiteVecLegacyImport — one-time migration from vectors.json.
func TestSQLiteVecLegacyImport(t *testing.T) {
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "vectors.json")
	fl, err := OpenFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(2))
	for i := 0; i < 10; i++ {
		if err := fl.Insert("old-"+itoa(i), randomEmbedding(rng, 256)); err != nil {
			t.Fatal(err)
		}
	}

	sv, err := OpenSQLite(filepath.Join(dir, "vectors.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sv.Close()

	n, err := sv.ImportFromFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if n != 10 {
		t.Fatalf("imported %d, want 10", n)
	}
	// Legacy vectors are 256d — their own index.
	oldVec := sv.idx[levelKey{"drawer", 256}].nodes["old-0"].vec
	q := make([]float64, len(oldVec))
	for i, x := range oldVec {
		q[i] = float64(x)
	}
	res, err := sv.Query(q, "drawer", 3, 0, false)
	if err != nil || len(res) == 0 || res[0].ID != "old-0" {
		t.Fatalf("query after import: %v %v", err, res)
	}
}
