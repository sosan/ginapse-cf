package clickhouse

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	core "ginapse-go/internal/core"
)

// Verifica que RankBM25 usa una única consulta sobre fts_postings (índice
// invertido ordenado por (project, term, doc_id)) en lugar de 2 por término,
// y que la fórmula Okapi BM25 no cambia.
func TestRankBM25SinglePostingsQuery(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := r.URL.Query().Get("query")
		if q == "" {
			q = string(body)
		}
		queries = append(queries, q)
		switch {
		case strings.Contains(q, "avg(doc_len)"):
			fmt.Fprintln(w, `{"n":3,"avgdl":3}`)
		case strings.Contains(q, "FROM fts_postings"):
			fmt.Fprintln(w, `{"term":"alice","doc_id":"d1","tf":2}`)
			fmt.Fprintln(w, `{"term":"alice","doc_id":"d2","tf":1}`)
			fmt.Fprintln(w, `{"term":"museum","doc_id":"d1","tf":1}`)
		case strings.Contains(q, "FROM fts_docs"):
			fmt.Fprintln(w, `{"doc_id":"d1","doc_len":4}`)
			fmt.Fprintln(w, `{"doc_id":"d2","doc_len":2}`)
		default:
			http.Error(w, "unexpected: "+q, http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	s := &Store{q: &httpQuerier{baseURL: srv.URL, client: srv.Client()}, database: "ginapse"}
	res, err := s.RankBM25("p", "alice museum", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 3 { // stats + postings (1 para todos los términos) + doc_len
		t.Fatalf("queries = %d, want 3:\n%s", len(queries), strings.Join(queries, "\n---\n"))
	}
	if !strings.Contains(queries[1], "term IN") {
		t.Fatalf("postings query no usa term IN: %s", queries[1])
	}
	if len(res) != 2 || res[0].Obs.ID != "d1" || res[1].Obs.ID != "d2" {
		t.Fatalf("resultados = %+v, want d1, d2", res)
	}

	idfAlice := math.Log1p((3.0 - 2.0 + 0.5) / (2.0 + 0.5))
	idfMuseum := math.Log1p((3.0 - 1.0 + 0.5) / (1.0 + 0.5))
	tfNorm := func(tf, dl float64) float64 {
		return tf * (core.BM25K1 + 1) / (tf + core.BM25K1*(1-core.BM25B+core.BM25B*(dl/3.0)))
	}
	wantD1 := idfAlice*tfNorm(2, 4) + idfMuseum*tfNorm(1, 4)
	wantD2 := idfAlice * tfNorm(1, 2)
	for _, r := range res {
		want := wantD1
		if r.Obs.ID == "d2" {
			want = wantD2
		}
		if math.Abs(r.Score-want) > 1e-9 {
			t.Fatalf("%s score=%v, want %v", r.Obs.ID, r.Score, want)
		}
	}
}
