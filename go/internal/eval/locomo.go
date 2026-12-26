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
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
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
			s.Conversation.Sessions = append(s.Conversation.Sessions, map[string]any{"session": key, "turns": turns})
		}
		out = append(out, s)
	}
	return out, nil
}

// LoCoMoProject — proyecto por muestra.
func LoCoMoProject(sampleID string) string { return "locomo-" + sampleID }

// IngestLoCoMo — ingeste vía el pipeline nativo MemSave (room derivado del
// topic_key = session_N, embed + index vectorial incluidos). Devuelve el nº de
// turnos y el mapa dia_id → ID asignado por el core (el core genera los IDs;
// el evidence del dataset referencia dia_id).
func IngestLoCoMo(c *core.GinapseCore, s LoCoMoSample) (int, map[string]string, error) {
	proj := LoCoMoProject(s.SampleID)
	type job struct {
		session string
		turn    locomoTurn
	}
	var jobs []job
	for _, sess := range s.Conversation.Sessions {
		key, _ := sess["session"].(string)
		turns, _ := sess["turns"].([]locomoTurn)
		for _, t := range turns {
			if t.DiaID == "" || t.Text == "" {
				continue
			}
			jobs = append(jobs, job{session: key, turn: t})
		}
	}
	// Paralelo: MemSave es sincrónico (scheduler inline) y el cuello es el
	// embed TEI (~0.6s/batch); en serie 5882 turnos tardarían ~1h.
	const workers = 4
	var wg sync.WaitGroup
	errCh := make(chan error, len(jobs))
	sem := make(chan struct{}, workers)
	ids := make(map[string]string, len(jobs))
	var mu sync.Mutex
	for i := range jobs {
		wg.Add(1)
		go func(j *job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			tk := j.session + "/" + j.turn.DiaID // único por turno; room = session_N
			res, err := c.MemSave(core.MemSaveInput{
				Title:     j.turn.DiaID + " " + j.turn.Speaker,
				Type:      "learning",
				Content:   j.turn.Text,
				TopicKey:  &tk,
				Scope:     "project",
				Project:   proj,
				SessionID: j.session, // session_N del dataset
				Privacy:   "local",
			})
			if err != nil {
				errCh <- err
				return
			}
			mu.Lock()
			ids[j.turn.DiaID] = res.ID
			mu.Unlock()
		}(&jobs[i])
	}
	wg.Wait()
	close(errCh)
	if err := <-errCh; err != nil {
		return 0, nil, err
	}
	return len(jobs), ids, nil
}

// LoCoMoReport — métricas agregadas estilo Engram (N preguntas con evidencia).
type LoCoMoReport struct {
	N        int          `json:"n"`
	R1       float64      `json:"r_at_1"`
	R50      float64      `json:"r_at_50"`
	R200     float64      `json:"r_at_200"`
	MRR      float64      `json:"mrr"`
	P50      float64      `json:"p_at_50"`
	Ingested int          `json:"ingested_turns"`
	Memory   MemoryReport `json:"memory"`
}

// MemoryReport — uso de RAM durante el benchmark: heap/sys del proceso Go y,
// si CLICKHOUSE_URL está seteado, memoria trackeada de CH y bytes en disco de
// las tablas (system.parts).
type MemoryReport struct {
	GoHeapAllocMB float64 `json:"go_heap_alloc_mb"`
	GoSysMB       float64 `json:"go_sys_mb"`
	CHMemoryMB    float64 `json:"clickhouse_memory_mb,omitempty"`
	CHPartsMB     float64 `json:"clickhouse_parts_mb,omitempty"`
}

// drainTEIQueue — espera a que la cola de TEI (métrica Prometheus
// text_embeddings_inference_queue_size) llegue a 0, hasta 10 min. Sin TEI_URL
// no hace nada.
func drainTEIQueue() {
	teiURL := strings.TrimSpace(os.Getenv("TEI_URL"))
	if teiURL == "" {
		return
	}
	deadline := time.Now().Add(10 * time.Minute)
	for time.Now().Before(deadline) {
		resp, err := http.Get(strings.TrimRight(teiURL, "/") + "/metrics")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			q := -1.0
			for _, line := range strings.Split(string(body), "\n") {
				name := ""
				if strings.HasPrefix(line, "text_embeddings_inference_queue_size ") {
					name = "text_embeddings_inference_queue_size"
				} else if strings.HasPrefix(line, "te_queue_size ") {
					name = "te_queue_size"
				}
				if name != "" {
					f, perr := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(line, name+" ")), 64)
					if perr == nil {
						q = f
					}
				}
			}
			if q == 0 {
				fmt.Fprintf(os.Stderr, "[locomo] cola TEI drenada\n")
				return
			}
		}
		time.Sleep(5 * time.Second)
	}
	fmt.Fprintf(os.Stderr, "[locomo] aviso: cola TEI no se drenó en 10 min, continúo\n")
}

func collectMemory() MemoryReport {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	rep := MemoryReport{
		GoHeapAllocMB: float64(m.HeapAlloc) / 1e6,
		GoSysMB:       float64(m.Sys) / 1e6,
	}
	chURL := strings.TrimSpace(os.Getenv("CLICKHOUSE_URL"))
	if chURL == "" {
		return rep
	}
	q := func(query string) (float64, bool) {
		req, err := http.NewRequest("GET", strings.TrimRight(chURL, "/")+"/?query="+url.QueryEscape(query), nil)
		if err != nil {
			return 0, false
		}
		req.SetBasicAuth(os.Getenv("CLICKHOUSE_USER"), os.Getenv("CLICKHOUSE_PASSWORD"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, false
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			return 0, false
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(string(body)), 64)
		if err != nil {
			return 0, false
		}
		return v, true
	}
	if v, ok := q("SELECT value FROM system.metrics WHERE metric = 'MemoryTracking'"); ok {
		rep.CHMemoryMB = v / 1e6
	}
	if v, ok := q("SELECT sum(bytes_on_disk) FROM system.parts WHERE active"); ok {
		rep.CHPartsMB = v / 1e6
	}
	return rep
}

// locomoCategoryAdversarial — categoría 5 del dataset LoCoMo: preguntas
// adversariales con `adversarial_answer` (sin respuesta). Engram las excluye
// de su benchmark de recuperación (N=1536 = categorías 1-4 con evidencia).
const locomoCategoryAdversarial = 5

// RunLoCoMo — ingest + eval. k debe ser ≥ 200 para cubrir R@200.
// excludeAdversarial omite la categoría 5 para alinear N con Engram (1536).
func RunLoCoMo(c *core.GinapseCore, samples []LoCoMoSample, k int, skipIngest, excludeAdversarial bool) (LoCoMoReport, error) {
	if k < 200 {
		k = 200
	}
	var rep LoCoMoReport
	cases := make([]core.EvalCase, 0, 2000)
	for _, s := range samples {
		proj := LoCoMoProject(s.SampleID)
		idMap := map[string]string{}
		if !skipIngest {
			t0 := time.Now()
			n, m, err := IngestLoCoMo(c, s)
			if err != nil {
				return rep, err
			}
			rep.Ingested += n
			idMap = m
			fmt.Fprintf(os.Stderr, "[locomo] ingest %s: %d turnos en %s\n", s.SampleID, n, time.Since(t0).Round(time.Millisecond))
		} else {
			// sin ingest no hay mapa dia_id→ID; se resuelve por topic_key
			for _, sess := range s.Conversation.Sessions {
				key, _ := sess["session"].(string)
				turns, _ := sess["turns"].([]locomoTurn)
				for _, t := range turns {
					if t.DiaID == "" {
						continue
					}
					if obs, ok, err := c.Store().FindByTopicKey(key+"/"+t.DiaID, proj, "project"); err == nil && ok {
						idMap[t.DiaID] = obs.ID
					}
				}
			}
		}
		for _, q := range s.QA {
			if excludeAdversarial && q.Category == locomoCategoryAdversarial {
				continue
			}
			ev := make([]string, 0, len(q.Evidence))
			for _, e := range q.Evidence {
				if id, ok := idMap[e]; ok { // dia_id → ID asignado por el core
					ev = append(ev, id)
				}
			}
			if len(ev) == 0 {
				continue
			}
			cases = append(cases, core.EvalCase{Query: q.Question, ExpectedIDs: ev, Project: &proj})
		}
	}
	// Consolidación nativa del core: un episodio buscable por room (session_N)
	// para las queries de agréación multi-turno.
	for _, s := range samples {
		proj := LoCoMoProject(s.SampleID)
		n, err := c.MemConsolidateEpisodes(proj)
		if err != nil {
			return rep, err
		}
		fmt.Fprintf(os.Stderr, "[locomo] episodios %s: %d\n", s.SampleID, n)
	}
	// Drenar la cola de TEI antes del eval: el ingest deja miles de requests
	// encolados y los EmbedQuery del eval esperarían minutos (> timeout).
	drainTEIQueue()
	t0 := time.Now()
	res, err := c.EvaluateRetrieval(cases, k)
	if err != nil {
		return rep, err
	}
	fmt.Fprintf(os.Stderr, "[locomo] eval %d casos en %s\n", len(cases), time.Since(t0).Round(time.Millisecond))
	rep.N = res.NumCases
	rep.R1, rep.R50, rep.R200, rep.MRR, rep.P50 = scoreLoCoMoCases(res.Cases)
	rep.Memory = collectMemory()
	fmt.Fprintf(os.Stderr, "[locomo] memoria: go heap=%.1fMB sys=%.1fMB ch=%.1fMB parts=%.1fMB\n",
		rep.Memory.GoHeapAllocMB, rep.Memory.GoSysMB, rep.Memory.CHMemoryMB, rep.Memory.CHPartsMB)
	return rep, nil
}

// scoreLoCoMoCases agrega R@1 / R@50 / R@200 / MRR / P@50 sobre los resultados
// de core.EvaluateRetrieval. RetrievedIDs incluye los turnos expandidos de los
// episodios recuperados, así que puede repetir IDs: se deduplica conservando el
// orden antes de contar hits, para que R@50 y P@50 nunca superen 1.
func scoreLoCoMoCases(cases []core.CaseResult) (r1, r50, r200, mrr, p50 float64) {
	for _, cr := range cases {
		want := map[string]bool{}
		for _, id := range cr.ExpectedIDs {
			want[id] = true
		}
		seen := make(map[string]bool, len(cr.RetrievedIDs))
		uniq := make([]string, 0, min(50, len(cr.RetrievedIDs)))
		for _, id := range cr.RetrievedIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			uniq = append(uniq, id)
		}
		h50 := 0
		for i, id := range uniq {
			if i >= 50 {
				break
			}
			if want[id] {
				h50++
				if i == 0 {
					r1++
				}
			}
		}
		if len(cr.ExpectedIDs) > 0 {
			r50 += float64(h50) / float64(len(cr.ExpectedIDs))
		}
		r200 += cr.RecallAtK
		mrr += cr.MRR
		if len(uniq) > 0 {
			p50 += float64(h50) / float64(min(50, len(uniq)))
		}
	}
	n := float64(len(cases))
	if n > 0 {
		r1 /= n
		r50 /= n
		r200 /= n
		mrr /= n
		p50 /= n
	}
	return r1, r50, r200, mrr, p50
}
