// enrichment.go — port of src/core/enrichment.ts (GraphEnrichmentPipeline,
// v0.5). Background batch jobs: re-score inferred relations, extract
// historical rationale, refresh topology cache, optional re-embed on drift.
// New Go surface (CLI `enrich`); TS exposes it only as a core method.
package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// TS constants.
const (
	rescoreBatchSize = 50
	reembedBatchSize = 100
	// RATIONALE_CONFIDENCE_THRESHOLD.
	rationaleConfidenceThreshold = 0.7
)

// PATTERN_RATIONALE — TS /\b(because|porque|ya que|dado que|since|as)\b/i.
var patternRationale = regexp.MustCompile(`(?i)\b(because|porque|ya que|dado que|since|as)\b`)

// EnrichmentJobType — TS union.
type EnrichmentJobType = string

const (
	JobRescoreRelations EnrichmentJobType = "rescore_relations"
	JobExtractRationale EnrichmentJobType = "extract_rationale"
	JobRefreshTopology  EnrichmentJobType = "refresh_topology"
	JobReEmbed          EnrichmentJobType = "re_embed"
)

// EnrichmentJob — TS EnrichmentResult shape (snake_case on the wire).
type EnrichmentJob struct {
	ID          string  `json:"id"`
	Project     string  `json:"project"`
	Type        string  `json:"type"`
	Status      string  `json:"status"` // pending | running | completed | failed
	StartedAt   int64   `json:"started_at"`
	CompletedAt *int64  `json:"completed_at"`
	Processed   int     `json:"processed"`
	Total       int     `json:"total"`
	Checkpoint  *string `json:"checkpoint"`
	Error       *string `json:"error"`
}

// RescoreResult — TS rescoreInferredRelations return.
type RescoreResult struct {
	Promoted  int `json:"promoted"`
	Demoted   int `json:"demoted"`
	Unchanged int `json:"unchanged"`
}

// GraphEnrichmentPipeline — TS class port. Only one job per project at a
// time (activeJobs map, mutex-guarded).
type GraphEnrichmentPipeline struct {
	store    Store
	vectors  Vectors
	embedder Embedder
	topology *ProjectTopology

	mu         sync.Mutex
	activeJobs map[string]*EnrichmentJob
}

func NewGraphEnrichmentPipeline(store Store, vectors Vectors, embedder Embedder, topology *ProjectTopology) *GraphEnrichmentPipeline {
	return &GraphEnrichmentPipeline{
		store:      store,
		vectors:    vectors,
		embedder:   embedder,
		topology:   topology,
		activeJobs: map[string]*EnrichmentJob{},
	}
}

// IsJobActive — TS isJobActive.
func (p *GraphEnrichmentPipeline) IsJobActive(project string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.activeJobs[project]
	return ok
}

// ListActiveJobs — TS listActiveJobs.
func (p *GraphEnrichmentPipeline) ListActiveJobs() []EnrichmentJob {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]EnrichmentJob, 0, len(p.activeJobs))
	for _, j := range p.activeJobs {
		out = append(out, *j)
	}
	return out
}

// ModelDrift — TS detectModelVersionChange return.
type ModelDrift struct {
	CurrentVersion string `json:"currentVersion"`
	Drift          bool   `json:"drift"`
}

// DetectModelVersionChange — TS detectModelVersionChange: compare the
// current embedder's model id against the version stamped in the vector
// store. Stores without version stamping (fixture stub) never drift.
func (p *GraphEnrichmentPipeline) DetectModelVersionChange() (ModelDrift, error) {
	currentVersion := p.embedder.ModelID()
	stored := ""
	if meta, ok := p.vectors.(VectorMeta); ok {
		v, err := meta.EmbedderVersion()
		if err != nil {
			return ModelDrift{}, nil // TS: try/catch ignore
		}
		stored = v
	}
	drift := stored != "" && currentVersion != "" && stored != currentVersion
	return ModelDrift{CurrentVersion: currentVersion, Drift: drift}, nil
}

// RescoreInferredRelations — TS rescoreInferredRelations: recompute cosine
// similarity of INFERRED relations; promote to EXTRACTED (≥0.90 when old
// <0.90) or demote to AMBIGUOUS (<0.70 when old ≥0.70).
func (p *GraphEnrichmentPipeline) RescoreInferredRelations(project string, job *EnrichmentJob) (RescoreResult, error) {
	var res RescoreResult

	observations, err := p.store.GetAll(project, 100_000)
	if err != nil {
		return res, err
	}
	seen := map[string]bool{}

	for i := range observations {
		if job != nil && job.Status == "failed" {
			break
		}
		rels, err := p.store.GetRelations(observations[i].ID)
		if err != nil {
			return res, err
		}
		for _, rel := range rels {
			if rel.Provenance != ProvInferred {
				continue
			}
			key := rel.SourceID + ":" + rel.TargetID
			if seen[key] {
				continue
			}
			seen[key] = true

			// Recompute similarity on drawer-level embeddings.
			src, okSrc, err := p.store.GetByID(rel.SourceID)
			if err != nil {
				return res, err
			}
			tgt, okTgt, err := p.store.GetByID(rel.TargetID)
			if err != nil {
				return res, err
			}
			if !okSrc || !okTgt {
				continue
			}
			srcEmb, err := p.embedder.Embed(&src)
			if err != nil {
				continue // TS: try/catch → continue
			}
			tgtEmb, err := p.embedder.Embed(&tgt)
			if err != nil {
				continue
			}
			newConfidence := CosineSim(srcEmb.Drawer, tgtEmb.Drawer)

			oldConfidence := rel.Strength
			if rel.ConfSet {
				oldConfidence = rel.Confidence
			}
			newProvenance := rel.Provenance
			if newProvenance == "" {
				newProvenance = ProvInferred
			}
			switch {
			case newConfidence >= 0.90 && oldConfidence < 0.90:
				newProvenance = ProvExtracted
				res.Promoted++
			case newConfidence < 0.70 && oldConfidence >= 0.70:
				newProvenance = ProvAmbiguous
				res.Demoted++
			default:
				res.Unchanged++
			}

			rel.Confidence = newConfidence
			rel.ConfSet = true
			rel.Strength = newConfidence
			rel.Provenance = newProvenance
			rel.ProvSet = true
			rel.CreatedAt = timeNowMs()
			if err := p.store.SaveRelation(rel); err != nil {
				return res, err
			}

			if job != nil {
				job.Processed++
				if job.Processed%rescoreBatchSize == 0 {
					cp := key
					job.Checkpoint = &cp
				}
			}
		}
	}
	return res, nil
}

// ExtractHistoricalRationale — TS extractHistoricalRationale: mine past
// observations for rationale patterns; create rationale observations +
// rationale_for edges retroactively.
func (p *GraphEnrichmentPipeline) ExtractHistoricalRationale(project string, job *EnrichmentJob) (map[string]int, error) {
	extracted := 0
	observations, err := p.store.GetAll(project, 100_000)
	if err != nil {
		return nil, err
	}
	for i := range observations {
		if job != nil && job.Status == "failed" {
			break
		}
		obs := &observations[i]
		loc := patternRationale.FindStringSubmatchIndex(obs.Content)
		if loc == nil {
			continue
		}

		// Skip if it already has a rationale_for relation.
		rels, err := p.store.GetRelations(obs.ID)
		if err != nil {
			return nil, err
		}
		hasRationale := false
		for _, r := range rels {
			if r.Type == "rationale_for" {
				hasRationale = true
				break
			}
		}
		if hasRationale {
			continue
		}

		reason := obs.Content[loc[0]:]
		reason = strings.TrimSpace(reason)
		if len(reason) < 10 {
			continue
		}

		rationaleObs, err := p.saveRationaleObservation(reason, obs)
		if err != nil {
			return nil, err
		}
		if rationaleObs == nil {
			continue
		}

		// evidence uses the matched keyword (TS match[1]).
		keyword := obs.Content[loc[2]:loc[3]]
		rel := Relation{
			SourceID:   rationaleObs.ID,
			TargetID:   obs.ID,
			Type:       "rationale_for",
			Strength:   rationaleConfidenceThreshold,
			Evidence:   fmt.Sprintf("pattern (retroactive): %s", keyword),
			CreatedAt:  timeNowMs(),
			Provenance: ProvInferred,
			ProvSet:    true,
			Confidence: rationaleConfidenceThreshold,
			ConfSet:    true,
			Extractor:  strPtr("pattern-regex-retro"),
		}
		if err := p.store.SaveRelation(rel); err != nil {
			return nil, err
		}
		extracted++

		if job != nil {
			job.Processed++
		}
	}
	return map[string]int{"extracted": extracted}, nil
}

// saveRationaleObservation — TS _saveRationaleObservation. Returns the
// existing observation when the content hash already exists (dedup).
func (p *GraphEnrichmentPipeline) saveRationaleObservation(reason string, target *Observation) (*Observation, error) {
	trimmed := reason
	if len(trimmed) > 500 {
		trimmed = trimmed[:500]
	}
	rationaleHash := hashContent16(trimmed)
	existing, ok, err := p.store.FindByHash(rationaleHash, target.Project, 0)
	if err != nil {
		return nil, err
	}
	if ok {
		return &existing, nil
	}

	title := trimmed
	if len(title) > 80 {
		title = title[:80]
	}
	now := timeNowMs()
	obs := Observation{
		ID:            GenerateID(),
		Title:         title,
		Type:          ObsRationale,
		Content:       trimmed,
		Verbatim:      nil,
		TopicKey:      nil,
		Scope:         target.Scope,
		Project:       target.Project,
		Room:          target.Room,
		SessionID:     target.SessionID,
		Agent:         target.Agent,
		PromptContext: nil,
		Privacy:       target.Privacy,
		ContentHash:   rationaleHash,
		Strength:      1.0,
		AccessCount:   0,
		LastAccessed:  now,
		Saliency:      0.55,
		EvidenceCount: 1,
		DuplicateCnt:  0,
		RevisionCnt:   0,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := p.store.Save(obs); err != nil {
		return nil, err
	}
	// Prod-only columns are not written by Save (local schema lacks them);
	// stamp them best-effort (no-op error when columns are absent).
	_ = p.store.Update(obs.ID, map[string]any{"saliency": 0.55, "evidence_count": 1})
	return &obs, nil
}

// RefreshTopologyCache — TS refreshTopologyCache.
func (p *GraphEnrichmentPipeline) RefreshTopologyCache(project string) error {
	if _, err := p.topology.ComputeWithRelations(project, true); err != nil {
		return err
	}
	_, err := p.topology.ComputeGrowthWithBeliefs(project, true)
	return err
}

// ReEmbedResult — TS reEmbedObservations return.
type ReEmbedResult struct {
	ReEmbedded int `json:"reEmbedded"`
}

// ReEmbedObservations — TS reEmbedObservations: only acts when the stored
// embedder version differs from the current one (real drift); rate-limited
// inserts refresh every vector of the project.
func (p *GraphEnrichmentPipeline) ReEmbedObservations(project string, ratePerSec float64, job *EnrichmentJob) (ReEmbedResult, error) {
	drift, err := p.DetectModelVersionChange()
	if err != nil {
		return ReEmbedResult{}, err
	}
	if !drift.Drift {
		// Not drifting: do nothing.
		if job != nil {
			job.Status = "completed"
		}
		return ReEmbedResult{ReEmbedded: 0}, nil
	}

	observations, err := p.store.GetAll(project, 100_000)
	if err != nil {
		return ReEmbedResult{}, err
	}
	if job != nil {
		job.Total = len(observations)
	}

	reEmbedded := 0
	if ratePerSec < 0.1 {
		ratePerSec = 0.1
	}
	rateDelay := time.Duration(float64(time.Second) / ratePerSec)
	lastTick := time.Now()

	for i := 0; i < len(observations); i += reembedBatchSize {
		if job != nil && job.Status == "failed" {
			break
		}
		end := i + reembedBatchSize
		if end > len(observations) {
			end = len(observations)
		}
		batch := observations[i:end]
		for j := range batch {
			obs := &batch[j]
			newEmb, err := p.embedder.Embed(obs)
			if err == nil {
				if err := p.vectors.Insert(obs.ID, newEmb); err == nil {
					reEmbedded++
					if job != nil {
						job.Processed++
					}
					// Rate limit.
					elapsed := time.Since(lastTick)
					if elapsed < rateDelay {
						time.Sleep(rateDelay - elapsed)
					}
					lastTick = time.Now()
				}
			}
			// TS: catch → skip on failure.
		}
		if job != nil && len(batch) > 0 {
			cp := batch[len(batch)-1].ID
			job.Checkpoint = &cp
		}
	}
	return ReEmbedResult{ReEmbedded: reEmbedded}, nil
}

// RunJob — TS runJob: dedup per project, run to completion, return the job
// record (Go: synchronous; TS awaited the same way).
func (p *GraphEnrichmentPipeline) RunJob(project string, jobType EnrichmentJobType, ratePerSec float64) (EnrichmentJob, error) {
	p.mu.Lock()
	if _, active := p.activeJobs[project]; active {
		p.mu.Unlock()
		return EnrichmentJob{}, fmt.Errorf("another enrichment job is already running for project %q", project)
	}
	job := &EnrichmentJob{
		ID:        GenerateID(),
		Project:   project,
		Type:      jobType,
		Status:    "running",
		StartedAt: timeNowMs(),
	}
	p.activeJobs[project] = job
	p.mu.Unlock()

	completedAt := timeNowMs()
	job.CompletedAt = &completedAt
	defer func() {
		p.mu.Lock()
		delete(p.activeJobs, project)
		p.mu.Unlock()
	}()

	var runErr error
	switch jobType {
	case JobRescoreRelations:
		_, runErr = p.RescoreInferredRelations(project, job)
	case JobExtractRationale:
		_, runErr = p.ExtractHistoricalRationale(project, job)
	case JobRefreshTopology:
		runErr = p.RefreshTopologyCache(project)
	case JobReEmbed:
		if ratePerSec <= 0 {
			ratePerSec = 5
		}
		_, runErr = p.ReEmbedObservations(project, ratePerSec, job)
	}
	if runErr != nil {
		job.Status = "failed"
		msg := runErr.Error()
		job.Error = &msg
	} else {
		job.Status = "completed"
	}
	return *job, nil
}

// hashContent16 — TS _hashContent: sha256 hex, first 16 chars.
func hashContent16(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])[:16]
}
