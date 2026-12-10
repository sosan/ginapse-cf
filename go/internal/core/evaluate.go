package core

// Fase 12 — retrieval evaluation (Dify-style RAG metrics over mem_search).

// EvalCase — one query with the observation IDs that should be retrieved.
type EvalCase struct {
	Query       string   `json:"query"`
	ExpectedIDs []string `json:"expected_ids"`
	Project     *string  `json:"project,omitempty"`
}

// CaseResult — per-case metrics.
type CaseResult struct {
	Query        string   `json:"query"`
	ExpectedIDs  []string `json:"expected_ids"`
	RetrievedIDs []string `json:"retrieved_ids"`
	RecallAtK    float64  `json:"recall_at_k"`
	PrecisionAtK float64  `json:"precision_at_k"`
	MRR          float64  `json:"mrr"` // 1/rank of first relevant hit
	Missing      []string `json:"missing"`
}

// EvalResult — aggregate over all cases.
type EvalResult struct {
	K            int          `json:"k"`
	NumCases     int          `json:"num_cases"`
	RecallAtK    float64      `json:"recall_at_k"`
	PrecisionAtK float64      `json:"precision_at_k"`
	MRR          float64      `json:"mrr"`
	Cases        []CaseResult `json:"cases"`
}

// EvaluateRetrieval — runs each case through the same hybrid search the
// mem_search tool uses and computes Recall@k / Precision@k / MRR.
func (c *GinapseCore) EvaluateRetrieval(cases []EvalCase, k int) (EvalResult, error) {
	if k <= 0 {
		k = 10
	}
	out := EvalResult{K: k, NumCases: len(cases)}
	episodeMembers := map[string][]string{} // room → IDs de turnos (cache)
	var sumR, sumP, sumM float64
	for _, tc := range cases {
		res, err := c.MemSearchFlat(MemSearchInput{
			Query: tc.Query, Project: tc.Project, Limit: int64(k), Detail: "L2",
		})
		if err != nil {
			return EvalResult{}, err
		}
		retrieved := make([]string, 0, len(res))
		for _, r := range res {
			retrieved = append(retrieved, r.ID)
			// Un episodio recuperado es contenedor de los turnos de su room:
			// cuenta como hit por ellos (están dentro del episodio).
			if r.Type == ObsEpisode && tc.Project != nil {
				room := ""
				if r.Room != nil {
					room = *r.Room
				}
				key := *tc.Project + "|" + room
				ids, ok := episodeMembers[key]
				if !ok {
					ids = []string{}
					if room == "" {
						all, err := c.store.GetAll(*tc.Project, 100000)
						if err == nil {
							for i := range all {
								if all[i].Type != ObsEpisode {
									ids = append(ids, all[i].ID)
								}
							}
						}
					} else {
						members, err := c.store.GetObsByRoom(room, *tc.Project, 100000)
						if err == nil {
							for i := range members {
								if members[i].Type != ObsEpisode {
									ids = append(ids, members[i].ID)
								}
							}
						}
					}
					episodeMembers[key] = ids
				}
				retrieved = append(retrieved, ids...)
			}
		}
		cr := CaseResult{Query: tc.Query, ExpectedIDs: tc.ExpectedIDs, RetrievedIDs: retrieved}
		want := map[string]bool{}
		for _, id := range tc.ExpectedIDs {
			want[id] = true
		}
		hits := 0
		seenHit := map[string]bool{}
		for i, id := range retrieved {
			if want[id] && !seenHit[id] {
				seenHit[id] = true
				hits++
				if cr.MRR == 0 {
					cr.MRR = 1 / float64(i+1)
				}
			}
		}
		got := map[string]bool{}
		for _, id := range retrieved {
			got[id] = true
		}
		for _, id := range tc.ExpectedIDs {
			if !got[id] {
				cr.Missing = append(cr.Missing, id)
			}
		}
		if len(tc.ExpectedIDs) > 0 {
			cr.RecallAtK = float64(hits) / float64(len(tc.ExpectedIDs))
		}
		if len(retrieved) > 0 {
			cr.PrecisionAtK = float64(hits) / float64(len(retrieved))
		}
		sumR += cr.RecallAtK
		sumP += cr.PrecisionAtK
		sumM += cr.MRR
		out.Cases = append(out.Cases, cr)
	}
	if len(cases) > 0 {
		out.RecallAtK = sumR / float64(len(cases))
		out.PrecisionAtK = sumP / float64(len(cases))
		out.MRR = sumM / float64(len(cases))
	}
	return out, nil
}
