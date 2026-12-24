package clickhouse

import (
	"fmt"
	"math"
	"strings"

	"ginapse-go/internal/core"
)

// BM25 document/query stats live in fts_docs (doc_id, doc_len) and
// fts_postings (project, term, doc_id, tf). They are maintained by the
// statement hooks on Save/update/Delete; see store_methods.go.
//
// Tokenization must match core.Tokenize, which mirrors
// ClickHouse splitByNonAlpha(lowerUTF8(...)).

const bm25DocLenFetchBatch = 1000

// RankBM25 scores the query against every document in the project using its
// inverted-index stats. It returns the top `limit` results sorted desc by
// score. Errors are returned verbatim; no silent fallback to the FTS path.
func (s *Store) RankBM25(project, query string, limit int) ([]core.SearchResult, error) {
	tokens := core.Tokenize(query)
	if len(tokens) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}

	// N and avgdl. ReplacingMergeTree: dedupe defensively.
	statRows, err := s.selectMaps(
		`SELECT count() AS n, avg(doc_len) AS avgdl FROM (
		   SELECT doc_id, max(doc_len) AS doc_len
		   FROM fts_docs FINAL WHERE project = {project:String}
		   GROUP BY doc_id
		 )`,
		map[string]string{"project": project})
	if err != nil {
		return nil, fmt.Errorf("bm25: corpus stats: %w", err)
	}
	if len(statRows) == 0 {
		return nil, nil
	}
	n := toInt64(statRows[0]["n"])
	avgdl := toFloat64(statRows[0]["avgdl"])
	if n == 0 {
		return nil, nil
	}

	// Una sola consulta sobre el índice invertido fts_postings, ordenado por
	// (project, term, doc_id): el IN de términos aprovecha la primary key y
	// evita el N+1 (antes 2 consultas por término: df + postings).
	// df se deriva del nº de doc_ids devueltos por término; FINAL deduplica.
	const dfCutoffRatio = 0.9
	maxDF := int64(float64(n) * dfCutoffRatio)
	postParams := map[string]string{"project": project}
	postPlaceholders := make([]string, 0, len(tokens))
	seenTok := make(map[string]bool, len(tokens))
	for _, tok := range tokens {
		if seenTok[tok] {
			continue
		}
		seenTok[tok] = true
		name := fmt.Sprintf("t%d", len(postPlaceholders))
		postParams[name] = tok
		postPlaceholders = append(postPlaceholders, "{"+name+":String}")
	}
	prows, err := s.selectMaps(
		`SELECT term, doc_id, sum(tf) AS tf FROM fts_postings FINAL
		 WHERE project = {project:String} AND term IN (`+joinComma(postPlaceholders)+`)
		 GROUP BY term, doc_id`,
		postParams)
	if err != nil {
		return nil, fmt.Errorf("bm25: postings: %w", err)
	}
	dfByTerm := map[string]int{}
	for _, r := range prows {
		dfByTerm[toString(r["term"])]++
	}
	idfByTerm := map[string]float64{}
	for term, df := range dfByTerm {
		if df == 0 || int64(df) > maxDF {
			continue
		}
		idfByTerm[term] = math.Log1p((float64(n) - float64(df) + 0.5) / (float64(df) + 0.5))
	}

	// Candidate doc IDs (unión de posting lists, solo términos válidos).
	candSet := map[string]bool{}
	for _, r := range prows {
		if _, ok := idfByTerm[toString(r["term"])]; !ok {
			continue
		}
		candSet[toString(r["doc_id"])] = true
	}
	if len(candSet) == 0 {
		return nil, nil
	}
	candidates := make([]string, 0, len(candSet))
	for id := range candSet {
		candidates = append(candidates, id)
	}

	// Fetch doc_len for candidates in batches.
	docLen := make(map[string]int64, len(candidates))
	for start := 0; start < len(candidates); start += bm25DocLenFetchBatch {
		end := start + bm25DocLenFetchBatch
		if end > len(candidates) {
			end = len(candidates)
		}
		batch := candidates[start:end]
		params := map[string]string{"project": project}
		placeholders := make([]string, 0, len(batch))
		for i, id := range batch {
			name := fmt.Sprintf("id%d", i)
			params[name] = id
			placeholders = append(placeholders, "{"+name+":String}")
		}
		q := `SELECT doc_id, max(doc_len) AS doc_len FROM fts_docs FINAL
			WHERE project = {project:String} AND doc_id IN (` + joinComma(placeholders) + `)
			GROUP BY doc_id`
		drows, err := s.selectMaps(q, params)
		if err != nil {
			return nil, fmt.Errorf("bm25: doc_len fetch: %w", err)
		}
		for _, r := range drows {
			docLen[toString(r["doc_id"])] = toInt64(r["doc_len"])
		}
	}

	// Score: for each doc, sum idf*tfNorm over query terms present in it.
	scores := map[string]float64{}
	for _, r := range prows {
		idf, ok := idfByTerm[toString(r["term"])]
		if !ok {
			continue
		}
		docID := toString(r["doc_id"])
		tf := toInt64(r["tf"])
		dl := docLen[docID]
		if tf <= 0 || dl <= 0 {
			continue
		}
		f := float64(tf)
		tfNorm := f * (core.BM25K1 + 1) / (f + core.BM25K1*(1-core.BM25B+core.BM25B*(float64(dl)/avgdl)))
		scores[docID] += idf * tfNorm
	}
	if len(scores) == 0 {
		return nil, nil
	}

	out := make([]core.SearchResult, 0, len(scores))
	for id, sc := range scores {
		out = append(out, core.SearchResult{Obs: core.Observation{ID: id}, Score: sc})
	}
	core.SortBM25Results(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// upsertFTSDocument (re)writes the FTS stats for a single document.
// Idempotent: deletes any existing rows first.
func (s *Store) upsertFTSDocument(project, docID, title, content string) error {
	if err := s.deleteFTSDocument(project, docID); err != nil {
		return err
	}
	doc := strings.TrimSpace(title + " " + content)
	tokens := core.Tokenize(doc)
	if err := s.insertRows("fts_docs", []string{"project", "doc_id", "doc_len"},
		[]map[string]any{{"project": project, "doc_id": docID, "doc_len": len(tokens)}}); err != nil {
		return err
	}
	if len(tokens) == 0 {
		return nil
	}
	tf := make(map[string]int, len(tokens))
	for _, t := range tokens {
		tf[t]++
	}
	rows := make([]map[string]any, 0, len(tf))
	for term, count := range tf {
		rows = append(rows, map[string]any{"project": project, "term": term, "doc_id": docID, "tf": count})
	}
	// insertRows requires non-empty; tf is non-empty here.
	return s.insertRows("fts_postings", []string{"project", "term", "doc_id", "tf"}, rows)
}

// deleteFTSDocument removes the stats rows for a document.
func (s *Store) deleteFTSDocument(project, docID string) error {
	if err := s.exec("DELETE FROM fts_docs WHERE project = {project:String} AND doc_id = {doc_id:String}",
		map[string]string{"project": project, "doc_id": docID}); err != nil {
		return fmt.Errorf("bm25: clear fts_docs for %s: %w", docID, err)
	}
	if err := s.exec("DELETE FROM fts_postings WHERE project = {project:String} AND doc_id = {doc_id:String}",
		map[string]string{"project": project, "doc_id": docID}); err != nil {
		return fmt.Errorf("bm25: clear fts_postings for %s: %w", docID, err)
	}
	return nil
}
