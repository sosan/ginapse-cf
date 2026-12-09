package core_test

import (
	"strings"
	"testing"
	"time"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

// Fase 12 — parent-child chunking: ingest documento → chunks con ParentID,
// y search que golpea un chunk reporta la cita al parent.
func TestIngestDocumentParentChild(t *testing.T) {
	st, err := store.Open(t.TempDir()+"/test.db", store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatal(err)
	}
	c := core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, stub.StableScheduler{})

	doc := strings.Repeat("Los tokens de sesión expiran en 24 horas. ", 40) +
		"El refresh rota el par de claves. " +
		strings.Repeat("La base usa índices btree en user_id. ", 40)
	res, err := c.IngestDocument(core.IngestDocumentInput{
		Title: "Notas de auth", Content: doc, Project: "demo", ChunkSize: 300, Overlap: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Chunks < 2 || len(res.ChunkIDs) != res.Chunks {
		t.Fatalf("chunks=%d ids=%d", res.Chunks, len(res.ChunkIDs))
	}
	// cada chunk tiene ParentID al parent
	for _, cid := range res.ChunkIDs {
		o, ok, err := st.GetByID(cid)
		if err != nil || !ok {
			t.Fatalf("chunk %s: ok=%v err=%v", cid, ok, err)
		}
		if o.ParentID == nil || *o.ParentID != res.ParentID {
			t.Fatalf("chunk %s parent=%v", cid, o.ParentID)
		}
	}
	// search que golpea un chunk trae la cita parent
	now := time.Now().UnixMilli()
	_ = now
	found := false
	for _, q := range []string{"refresh rota", "tokens de sesión", "índices btree"} {
		out, err := c.MemSearchFlat(core.MemSearchInput{Query: q, Project: strp("demo"), Limit: 5, Detail: "L2"})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range out {
			if r.ParentID != nil && *r.ParentID == res.ParentID {
				found = true
				hasCite := false
				for _, s := range r.Sources {
					if s == "parent:"+res.ParentID {
						hasCite = true
					}
				}
				if !hasCite {
					t.Fatalf("chunk %s sin cita parent en sources=%v", r.ID, r.Sources)
				}
			}
		}
	}
	if !found {
		t.Fatal("ningún chunk recuperado con parent_id")
	}
}

func strp(s string) *string { return &s }
