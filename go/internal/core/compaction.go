// Package core — compaction (Fase 4): port of src/core/compaction.ts.
//
// ProjectCompaction archives stale/never-accessed observations into a
// compressed blob, extracting fresh memories from the blob first; used by
// mem_compact_project / mem_maybe_compact_project and the object form of
// mem_session_end (compress → compactSession).
//
// NOTE on storage: TS compactSession writes {archived_at, compressed_blob}
// via store.updateSession — columns that don't exist in the local SQLite
// schema (latent TS bug). Go writes them to the complementary session_ext
// table via MarkSessionCompressed (prod wiring creates it).
package core

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const compactionDayMs = 24 * 60 * 60 * 1000

// CompactionOptions — TS ProjectCompactionOptions.
type CompactionOptions struct {
	Threshold  *int64 // default 1000 (maybeCompact)
	AgeDays    *int64 // default 30
	MaxArchive *int64 // default 100
	KeepRounds *int64 // default 10 (compactSession)
}

// CompactionResult — TS ProjectCompactionResult.
type CompactionResult struct {
	Project        string `json:"project"`
	Archived       int64  `json:"archived"`
	Extracted      int64  `json:"extracted"`
	BeliefsFormed  int64  `json:"beliefs_formed"`
	CompressedBlob string `json:"compressed_blob"`
}

// ExtractedMemory — TS ExtractedMemory.
type ExtractedMemory struct {
	Category string
	Title    string
	Content  string
	Type     ObsType
}

// ─────────────────────────────────────────────
// MemoryExtractor — regex line classifier
// ─────────────────────────────────────────────

type MemoryExtractor struct{}

// categoryForRegexes mirror TS categoryFor() in order; first match wins.
var (
	reStripPrefix = regexp.MustCompile(`(?i)^(decision|learning|pattern|gotcha|question|reference|action|observation)\s*[:\-]\s*`)
	reDecision    = regexp.MustCompile(`^(decision|decided)\b|\b(use|choose|chose)\b`)
	reCmpLearning = regexp.MustCompile(`^(learning|learned)\b`)
	reCmpPattern  = regexp.MustCompile(`^pattern\b|\balways\b`)
	reCmpGotcha   = regexp.MustCompile(`^(gotcha|pitfall|edge case)\b`)
	reCmpQuestion = regexp.MustCompile(`^(question|todo\?)\b`)
	reCmpRefernce = regexp.MustCompile(`^(reference|ref|rfc|http)\b`)
	reCmpAction   = regexp.MustCompile(`^(action|todo|next)\b`)
	reCmpObserve  = regexp.MustCompile(`^(observation|observed)\b`)
)

func (MemoryExtractor) categoryFor(line string) (string, bool) {
	switch {
	case reDecision.MatchString(line):
		return "decision", true
	case reCmpLearning.MatchString(line):
		return "learning", true
	case reCmpPattern.MatchString(line):
		return "pattern", true
	case reCmpGotcha.MatchString(line):
		return "gotcha", true
	case reCmpQuestion.MatchString(line) || strings.HasSuffix(line, "?"):
		return "question", true
	case reCmpRefernce.MatchString(line):
		return "reference", true
	case reCmpAction.MatchString(line):
		return "action", true
	case reCmpObserve.MatchString(line):
		return "observation", true
	}
	return "", false
}

func (MemoryExtractor) typeFor(category string) ObsType {
	switch category {
	case "decision":
		return "decision"
	case "learning":
		return "learning"
	case "pattern":
		return "pattern"
	case "gotcha":
		return "bugfix"
	case "reference":
		return "config"
	default:
		return "discovery"
	}
}

// Extract — TS extract(text).
func (e MemoryExtractor) Extract(text string) []ExtractedMemory {
	var memories []ExtractedMemory
	for _, raw := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' }) {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		category, ok := e.categoryFor(lower)
		if !ok {
			continue
		}
		content := string(reStripPrefix.ReplaceAll([]byte(line), nil))
		memories = append(memories, ExtractedMemory{
			Category: category,
			Title:    BuildExcerpt(content, 80),
			Content:  content,
			Type:     e.typeFor(category),
		})
	}
	return memories
}

// ─────────────────────────────────────────────
// ProjectCompaction
// ─────────────────────────────────────────────

type ProjectCompaction struct {
	store     Store
	vectors   Vectors
	embedder  Embedder
	extractor MemoryExtractor
}

func NewProjectCompaction(store Store, vectors Vectors, embedder Embedder) *ProjectCompaction {
	return &ProjectCompaction{store: store, vectors: vectors, embedder: embedder}
}

// MaybeCompact — TS maybeCompact: only compact above the threshold.
func (p *ProjectCompaction) MaybeCompact(project string, opts CompactionOptions) (*CompactionResult, error) {
	threshold := int64(1_000)
	if opts.Threshold != nil {
		threshold = *opts.Threshold
	}
	observations, err := p.store.GetAll(project, 100_000)
	if err != nil {
		return nil, err
	}
	if int64(len(observations)) <= threshold {
		return nil, nil
	}
	res, err := p.CompactProject(project, opts)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// CompactProject — TS compactProject: archive stale (older than ageDays) or
// never-accessed observations, oldest/least-used first, up to maxArchive;
// extract memories from the blob; consolidate beliefs since the cutoff.
func (p *ProjectCompaction) CompactProject(project string, opts CompactionOptions) (CompactionResult, error) {
	ageDays := int64(30)
	if opts.AgeDays != nil {
		ageDays = *opts.AgeDays
	}
	maxArchive := int64(100)
	if opts.MaxArchive != nil {
		maxArchive = *opts.MaxArchive
	}
	cutoff := timeNowMs() - ageDays*compactionDayMs
	observations, err := p.store.GetAll(project, 100_000)
	if err != nil {
		return CompactionResult{}, err
	}

	var candidates []Observation
	for _, o := range observations {
		if o.ArchivedAt != nil || o.DeletedAt != nil || o.Pinned {
			continue
		}
		if o.CreatedAt < cutoff || o.AccessCount == 0 {
			candidates = append(candidates, o)
		}
	}
	sortForCompaction(candidates)
	if int64(len(candidates)) > maxArchive {
		candidates = candidates[:maxArchive]
	}

	blob := buildCompactionBlob(candidates)
	extracted, err := p.saveExtractedMemories(project, candidates, blob)
	if err != nil {
		return CompactionResult{}, fmt.Errorf("compactProject extract: %w", err)
	}

	for _, obs := range candidates {
		if err := p.store.Archive(obs.ID); err != nil {
			return CompactionResult{}, fmt.Errorf("compactProject archive: %w", err)
		}
	}

	consolidation, err := NewConsolidationPipeline(p.store, p.vectors, p.embedder).Consolidate(project, cutoff)
	if err != nil {
		return CompactionResult{}, fmt.Errorf("compactProject consolidate: %w", err)
	}

	return CompactionResult{
		Project:        project,
		Archived:       int64(len(candidates)),
		Extracted:      int64(extracted),
		BeliefsFormed:  consolidation.BeliefsFormed,
		CompressedBlob: blob,
	}, nil
}

// CompactSession — TS compactSession: keep the last keepRounds timeline
// entries, archive the rest into a blob recorded in session_ext.
func (p *ProjectCompaction) CompactSession(sessionID string, opts CompactionOptions) (*CompactionResult, error) {
	session, ok, err := p.store.GetSession(sessionID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	keepRounds := int64(10)
	if opts.KeepRounds != nil {
		keepRounds = *opts.KeepRounds
	}
	timeline, err := p.store.Timeline(sessionID)
	if err != nil {
		return nil, err
	}
	keep := keepRounds
	if keep > int64(len(timeline)) {
		keep = int64(len(timeline))
	}
	toArchive := timeline[:int64(len(timeline))-keep]
	blob := buildCompactionBlob(toArchive)
	extracted, err := p.saveExtractedMemories(session.Project, toArchive, blob)
	if err != nil {
		return nil, err
	}

	for _, obs := range toArchive {
		if err := p.store.Archive(obs.ID); err != nil {
			return nil, err
		}
	}
	// TS: updateSession({archived_at, compressed_blob}) — columns absent from
	// the local schema (latent TS bug). Go: session_ext complementary table.
	ext, ok := p.store.(SessionExtStore)
	if !ok {
		return nil, fmt.Errorf("compactSession: store does not support session_ext")
	}
	if err := ext.MarkSessionCompressed(sessionID, blob, timeNowMs()); err != nil {
		return nil, err
	}

	return &CompactionResult{
		Project:        session.Project,
		Archived:       int64(len(toArchive)),
		Extracted:      int64(extracted),
		BeliefsFormed:  0,
		CompressedBlob: blob,
	}, nil
}

// saveExtractedMemories — TS saveExtractedMemories: dedup via content hash
// (reinforce existing), otherwise save as a fresh observation with
// topic_key compressed/<category>, room "compressed", agent memory-extractor,
// then embed + index synchronously (TS compaction embeds inline, not via
// the scheduler).
func (p *ProjectCompaction) saveExtractedMemories(project string, source []Observation, blob string) (int, error) {
	sourceSession := "compressed"
	if len(source) > 0 && source[0].SessionID != "" {
		sourceSession = source[0].SessionID
	}
	saved := 0
	for _, memory := range p.extractor.Extract(blob) {
		contentHash := HashObservation(memory.Title, memory.Type, memory.Content, "project")
		existing, ok, err := p.store.FindByHash(contentHash, project, 0)
		if err != nil {
			return saved, err
		}
		if ok {
			if err := p.store.Reinforce(existing.ID); err != nil {
				return saved, err
			}
			continue
		}
		now := timeNowMs()
		topicKey := "compressed/" + memory.Category
		room := "compressed"
		agent := "memory-extractor"
		obs := Observation{
			ID:           GenerateID(),
			Title:        memory.Title,
			Type:         memory.Type,
			Content:      memory.Content,
			TopicKey:     &topicKey,
			Scope:        "project",
			Project:      project,
			Room:         &room,
			SessionID:    sourceSession,
			Agent:        &agent,
			Privacy:      "public",
			ContentHash:  contentHash,
			Strength:     1.0,
			AccessCount:  0,
			LastAccessed: now,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if _, err := p.store.Save(obs); err != nil {
			return saved, fmt.Errorf("saveExtractedMemories(%s): %w", memory.Category, err)
		}
		embs, err := p.embedder.Embed(&obs)
		if err != nil {
			return saved, err
		}
		if err := p.vectors.Insert(obs.ID, embs); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}

// buildCompactionBlob — TS: candidates.map(o => `# ${o.title}\n${o.content}`).join("\n\n---\n\n").
func buildCompactionBlob(obs []Observation) string {
	parts := make([]string, 0, len(obs))
	for _, o := range obs {
		parts = append(parts, "# "+o.Title+"\n"+o.Content)
	}
	return strings.Join(parts, "\n\n---\n\n")
}

// sortForCompaction — TS sort: access_count asc, then created_at asc.
func sortForCompaction(candidates []Observation) {
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.AccessCount != b.AccessCount {
			return a.AccessCount < b.AccessCount
		}
		return a.CreatedAt < b.CreatedAt
	})
}

// ── Core method surface (TS ginapse.ts mem_compact_project) ──────────────

func (c *GinapseCore) MemCompactProject(project string, opts CompactionOptions) (CompactionResult, error) {
	return c.compaction.CompactProject(project, opts)
}

func (c *GinapseCore) MemMaybeCompactProject(project string, opts CompactionOptions) (*CompactionResult, error) {
	return c.compaction.MaybeCompact(project, opts)
}

// SessionExtStore — optional store capability: record compaction output in
// the complementary session_ext table (created by the prod wiring).
type SessionExtStore interface {
	MarkSessionCompressed(id, blob string, archivedAt int64) error
}
