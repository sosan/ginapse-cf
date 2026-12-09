// locomo.go — benchmark LoCoMo público (snap-research/locomo) para ginapse-go.
//
// Metodología estilo Engram: se ingieren los turnos de cada conversación como
// observaciones (ID = dia_id, p.ej. "D1:3") en un proyecto por muestra
// (locomo-<sample_id>), y se mide recuperación de evidencia con las preguntas
// del dataset: R@1 / R@50 / R@200 / MRR / P@50 sobre mem_search (hybrid).
//
// Uso: ginapse eval-locomo --data locomo10.json [--k 200]
package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	core "ginapse-go/internal/core"
)

// LoCoMoSample — una muestra del dataset (conversation + qa).
type LoCoMoSample struct {
	SampleID     string             `json:"sample_id"`
	Conversation LoCoMoConversation `json:"conversation"`
	QA           []LoCoMoQA         `json:"qa"`
}

type LoCoMoConversation struct {
	Sessions []map[string]any `json:"-"` // se rellena manualmente (campos dinámicos session_N)
}

type LoCoMoQA struct {
	Question string          `json:"question"`
	Answer   json.RawMessage `json:"answer"` // string o número según categoría
	Evidence []string        `json:"evidence"`
	Category int             `json:"category"`
}

// locomoRaw — shape del JSON real: conversation tiene session_1..session_N
// como listas de turnos {speaker, dia_id, text}.
type locomoRaw struct {
	SampleID     string                     `json:"sample_id"`
	Conversation map[string]json.RawMessage `json:"conversation"`
	QA           []LoCoMoQA                 `json:"qa"`
}

type locomoTurn struct {
	Speaker string `json:"speaker"`
	DiaID   string `json:"dia_id"`
	Text    string `json:"text"`
}

// LoadLoCoMo — lee el dataset (locomo10.json).
func LoadLoCoMo(path string) ([]LoCoMoSample, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw []locomoRaw
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("locomo: %w", err)
	}
	out := make([]LoCoMoSample, 0, len(raw))
	for _, r := range raw {
		s := LoCoMoSample{SampleID: r.SampleID, QA: r.QA}
		for key, v := range r.Conversation {
			if !strings.HasPrefix(key, "session_") || strings.HasSuffix(key, "_date_time") {
				continue
			}
			var turns []locomoTurn
			if err := json.Unmarshal(v, &turns); err != nil {
				return nil, fmt.Errorf("locomo %s %s: %w", r.SampleID, key, err)
			}
			s.Conversation.Sessions = append(s.Conversation.Sessions, map[string]any{"turns": turns})
		}
		out = append(out, s)
	}
	return out, nil
}

// LoCoMoProject — proyecto por muestra.
func LoCoMoProject(sampleID string) string { return "locomo-" + sampleID }

// IngestLoCoMo — guarda cada turno como observación con ID = dia_id para que
// el evidence del dataset matchee directamente.
func IngestLoCoMo(c *core.GinapseCore, s LoCoMoSample) (int, error) {
	proj := LoCoMoProject(s.SampleID)
	type job struct {
		obs core.Observation
	}
	var jobs []job
	for _, sess := range s.Conversation.Sessions {
		turns, _ := sess["turns"].([]locomoTurn)
		for _, t := range turns {
			if t.DiaID == "" || t.Text == "" {
				continue
			}
			title := t.DiaID + " " + t.Speaker
			content := t.Text
			// ID único global: los dia_id (D1:3) se repiten entre muestras
			obsID := s.SampleID + "_" + t.DiaID
			jobs = append(jobs, job{obs: core.Observation{
				ID: obsID, Title: title, Type: "learning",
				Content: content, Project: proj, Scope: "project", Privacy: "local",
				ContentHash: core.HashObservation(title, "learning", content, "project"),
				Strength:    1, CreatedAt: int64(len(jobs)), UpdatedAt: int64(len(jobs)),
			}})
		}
	}
	// Ingest paralelo: cada Embed son 4 textos en un batch TEI (~0.6s);
	// en serie 5882 turnos tardarían ~1h.
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, len(jobs))
	sem := make(chan struct{}, workers)
	for i := range jobs {
		wg.Add(1)
		go func(j *job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if _, err := c.Store().Save(j.obs); err != nil {
				errCh <- err
				return
			}
			// Embedding real (TEI en prod): sin él la búsqueda semántica no
			// recupera nada (Save directo no embedifica).
			emb, err := c.Embedder().Embed(&j.obs)
			if err != nil {
				errCh <- err
				return
			}
			if err := c.Vectors().Insert(j.obs.ID, emb); err != nil {
				errCh <- err
			}
		}(&jobs[i])
	}
	wg.Wait()
	close(errCh)
	if err := <-errCh; err != nil {
		return 0, err
	}
	return len(jobs), nil
}

// LoCoMoReport — métricas agregadas estilo Engram (N preguntas con evidencia).
type LoCoMoReport struct {
	N        int     `json:"n"`
	R1       float64 `json:"r_at_1"`
	R50      float64 `json:"r_at_50"`
	R200     float64 `json:"r_at_200"`
	MRR      float64 `json:"mrr"`
	P50      float64 `json:"p_at_50"`
	Ingested int     `json:"ingested_turns"`
}

// RunLoCoMo — ingest + eval. k debe ser ≥ 200 para cubrir R@200.
func RunLoCoMo(c *core.GinapseCore, samples []LoCoMoSample, k int) (LoCoMoReport, error) {
	if k < 200 {
		k = 200
	}
	var rep LoCoMoReport
	cases := make([]core.EvalCase, 0, 2000)
	for _, s := range samples {
		t0 := time.Now()
		n, err := IngestLoCoMo(c, s)
		if err != nil {
			return rep, err
		}
		rep.Ingested += n
		fmt.Fprintf(os.Stderr, "[locomo] ingest %s: %d turnos en %s\n", s.SampleID, n, time.Since(t0).Round(time.Millisecond))
		proj := LoCoMoProject(s.SampleID)
		for _, q := range s.QA {
			ev := make([]string, 0, len(q.Evidence))
			for _, e := range q.Evidence {
				if strings.Contains(e, ":") { // "D1:3" válido; "D" suelto no
					ev = append(ev, s.SampleID+"_"+e)
				}
			}
			if len(ev) == 0 {
				continue
			}
			cases = append(cases, core.EvalCase{Query: q.Question, ExpectedIDs: ev, Project: &proj})
		}
	}
	t0 := time.Now()
	res, err := c.EvaluateRetrieval(cases, k)
	if err != nil {
		return rep, err
	}
	fmt.Fprintf(os.Stderr, "[locomo] eval %d casos en %s\n", len(cases), time.Since(t0).Round(time.Millisecond))
	rep.N = res.NumCases
	var r1, r50, r200, mrr, p50 float64
	for _, cr := range res.Cases {
		want := map[string]bool{}
		for _, id := range cr.ExpectedIDs {
			want[id] = true
		}
		h50 := 0
		for i, id := range cr.RetrievedIDs {
			if !want[id] {
				continue
			}
			if i == 0 {
				r1++
			}
			if i < 50 {
				h50++
			}
		}
		r50 += float64(h50) / float64(len(cr.ExpectedIDs))
		r200 += cr.RecallAtK
		mrr += cr.MRR
		if len(cr.RetrievedIDs) > 0 {
			p50 += float64(h50) / float64(min(50, len(cr.RetrievedIDs)))
		}
	}
	n := float64(rep.N)
	if n > 0 {
		rep.R1 = r1 / n
		rep.R50 = r50 / n
		rep.R200 = r200 / n
		rep.MRR = mrr / n
		rep.P50 = p50 / n
	}
	return rep, nil
}
