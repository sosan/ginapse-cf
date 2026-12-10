// Package core — ports of src/core/types.ts + interfaces.ts (SQLite local shape).
//
// Parity contract notes:
//   - Observation mirrors EXACTLY the 25 columns of migrations/001_init.sql,
//     because SELECT * rows are serialized to MCP output. v0.2+ columns that
//     don't exist in the local schema (saliency, pinned, relation_degree,
//     contradiction_count, project_centrality, evidence_count, merged_from)
//     are intentionally NOT part of the struct — TS sees them as undefined.
//   - Graph JSON output: field names are the TS camel/snake keys verbatim.
package core

// Observation — the core unit of memory (DB row shape, 25 columns).
type Observation struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	Type          ObsType `json:"type"`
	Content       string  `json:"content"`
	Verbatim      *string `json:"verbatim"`
	TopicKey      *string `json:"topic_key"`
	Scope         string  `json:"scope"`
	Project       string  `json:"project"`
	Room          *string `json:"room"`
	SessionID     string  `json:"session_id"`
	Agent         *string `json:"agent"`
	PromptContext *string `json:"prompt_context"`
	Privacy       string  `json:"privacy"`
	ContentHash   string  `json:"content_hash"`
	Strength      float64 `json:"strength"`
	AccessCount   int64   `json:"access_count"`
	LastAccessed  int64   `json:"last_accessed"`
	ArchivedAt    *int64  `json:"archived_at"`
	SupersededBy  *string `json:"superseded_by"`
	ParentID      *string `json:"parent_id,omitempty"` // Fase 12 — parent document of a chunk
	DuplicateCnt  int64   `json:"duplicate_count"`
	RevisionCnt   int64   `json:"revision_count"`
	LastSeenAt    *int64  `json:"last_seen_at"`
	DeletedAt     *int64  `json:"deleted_at"`
	CreatedAt     int64   `json:"created_at"`
	UpdatedAt     int64   `json:"updated_at"`

	// Pinned — prod-only column (EnsureProdSchema adds it). NOT on the wire:
	// the local schema has no such column and TS local rows carry
	// `pinned: undefined`, which JSON.stringify omits — json:"-" mirrors
	// that exactly. Used by the decay job / compaction immunity in prod.
	Pinned bool `json:"-"`

	// v0.5 cognitive-architecture columns (prod-only, EnsureProdSchema):
	// same json:"-" treatment as Pinned — TS local rows carry undefined for
	// all of them, so the wire shape stays byte-identical.
	Saliency           float64 `json:"-"`
	RelationDegree     int64   `json:"-"`
	ContradictionCount int64   `json:"-"`
	ProjectCentrality  float64 `json:"-"`
	EvidenceCount      int64   `json:"-"`
}

type ObsType = string

const (
	ObsBugfix       ObsType = "bugfix"
	ObsArchitecture ObsType = "architecture"
	ObsDecision     ObsType = "decision"
	ObsPattern      ObsType = "pattern"
	ObsConfig       ObsType = "config"
	ObsDiscovery    ObsType = "discovery"
	ObsLearning     ObsType = "learning"
	ObsRationale    ObsType = "rationale"
	ObsEpisode      ObsType = "episode"
)

var ObsTypes = []ObsType{ObsBugfix, ObsArchitecture, ObsDecision, ObsPattern, ObsConfig, ObsDiscovery, ObsLearning, ObsEpisode}

type PrivacyLevel = string

const (
	PrivacyPublic   PrivacyLevel = "public"
	PrivacyLocal    PrivacyLevel = "local"
	PrivacySession  PrivacyLevel = "session"
	PrivacyRedacted PrivacyLevel = "redacted"
)

// Session — DB row shape (001_init.sql sessions table).
type Session struct {
	ID            string  `json:"id"`
	Project       string  `json:"project"`
	Agent         *string `json:"agent"`
	Summary       *string `json:"summary"`
	Goal          *string `json:"goal"`
	Discoveries   *string `json:"discoveries"`
	Accomplished  *string `json:"accomplished"`
	NextSteps     *string `json:"next_steps"`
	Files         *string `json:"files"`
	BeliefsFormed string  `json:"beliefs_formed"` // TEXT column, default '[]'
	EpisodeID     *string `json:"episode_id"`
	StartedAt     int64   `json:"started_at"`
	EndedAt       *int64  `json:"ended_at"`
}

// Relation — graph edge (DB row shape).
// ProvSet/ConfSet reproduce TS `provenance ?? "EXTRACTED"` /
// `confidence ?? strength` semantics at save time (seed rows omit both).
type Relation struct {
	SourceID   string  `json:"source_id"`
	TargetID   string  `json:"target_id"`
	Type       string  `json:"type"`
	Strength   float64 `json:"strength"`
	Evidence   string  `json:"evidence"`
	CreatedAt  int64   `json:"created_at"`
	Provenance string  `json:"provenance"`
	ProvSet    bool    `json:"-"`
	Confidence float64 `json:"confidence"`
	ConfSet    bool    `json:"-"`
	Extractor  *string `json:"extractor"`
}

type RelationProvenance = string

const (
	ProvUser      RelationProvenance = "USER"
	ProvExtracted RelationProvenance = "EXTRACTED"
	ProvInferred  RelationProvenance = "INFERRED"
	ProvAmbiguous RelationProvenance = "AMBIGUOUS"
)

type Belief struct {
	ID             string   `json:"id"`
	Project        string   `json:"project"`
	Statement      string   `json:"statement"`
	Confidence     float64  `json:"confidence"`
	EvidenceIDs    []string `json:"evidence_ids"`
	ContradictedBy []string `json:"contradicted_by"`
	Pinned         bool     `json:"pinned"`
	CreatedAt      int64    `json:"created_at"`
	UpdatedAt      int64    `json:"updated_at"`
	DeletedAt      *int64   `json:"deleted_at"`
}

type GraphNode struct {
	Obs       Observation `json:"obs"`
	Relations []Relation  `json:"relations"`
}

// SectorEmbedding — EmbeddingMap (root/wing/room/drawer).
type EmbeddingMap struct {
	Root   []float64
	Wing   []float64
	Room   []float64
	Drawer []float64
}

type VectorMatch struct {
	ID    string  `json:"id"`
	Score float64 `json:"score"`
}

type SearchOpts struct {
	Project         *string
	Scope           string // "project" | "personal" | "all"
	Types           []ObsType
	IncludeArchived bool
	Limit           int // 0 → caller default
	Since           int64
	// Metadata filters (Fase 12): match on observation fields.
	Room     *string
	Agent    *string
	TopicKey *string
}

// MetadataFilters — non-nil metadata filters of SearchOpts as field/value pairs,
// for stores that build WHERE clauses dynamically.
func (o SearchOpts) MetadataFilters() map[string]string {
	m := map[string]string{}
	if o.Room != nil {
		m["room"] = *o.Room
	}
	if o.Agent != nil {
		m["agent"] = *o.Agent
	}
	if o.TopicKey != nil {
		m["topic_key"] = *o.TopicKey
	}
	return m
}

type SearchResult struct {
	Obs     Observation
	Score   float64
	Excerpt string
	Sources []string
}

type SaveResult struct {
	ID     string `json:"id"`
	Status string `json:"status"` // saved|updated|duplicate|archived
}

// StoreStats / results bundles (StatsResult merges stats + embedder info).
type StoreStats struct {
	TotalObservations int64             `json:"total_observations"`
	ByType            map[ObsType]int64 `json:"by_type"`
	ByProject         map[string]int64  `json:"by_project"`
	Archived          int64             `json:"archived"`
	Deleted           int64             `json:"deleted"`
	AvgStrength       float64           `json:"avg_strength"`
	TotalSessions     int64             `json:"total_sessions"`
	TotalRelations    int64             `json:"total_relations"`
}

type PreferencePattern struct {
	ObsType     ObsType `json:"obs_type"`
	TopicFamily string  `json:"topic_family"`
	AccessCount int64   `json:"access_count"`
}

type CompactResult struct {
	ID              string          `json:"id"`
	URI             string          `json:"uri"` // ginapse://obs/<id> — v0.7
	Title           string          `json:"title"`
	Type            ObsType         `json:"type"`
	TopicKey        *string         `json:"topic_key"`
	Room            *string         `json:"room"`
	Project         string          `json:"project"`
	Detail          string          `json:"detail"` // L0 | L1 | L2
	Excerpt         jsonOptString   `json:"excerpt,omitempty"`
	Content         jsonOptString   `json:"content,omitempty"`
	Verbatim        jsonOptNullable `json:"verbatim,omitempty"`
	Score           float64         `json:"score"`
	Strength        float64         `json:"strength"`
	CreatedAt       int64           `json:"created_at"`
	RelationContext string          `json:"relation_context,omitempty"`
	ParentID        *string         `json:"parent_id,omitempty"` // Fase 12 — parent document of a chunk
	Sources         []string        `json:"sources,omitempty"`
}

// jsonOptString — string | absent (never null).
type jsonOptString []byte

func (j jsonOptString) MarshalJSON() ([]byte, error) { return j, nil }

// jsonOptNullable — string | null | absent; "null" literal marshals to JSON null.
type jsonOptNullable []byte

func (j jsonOptNullable) MarshalJSON() ([]byte, error) { return j, nil }

func optStr(s string) jsonOptString { s2, _ := jsonMarshal(s); return s2 }

func optNullableStr(s string) jsonOptNullable { // string value (non-null)
	b, _ := jsonMarshal(s)
	return b
}

func optNullableNull() jsonOptNullable { return jsonOptNullable([]byte("null")) }

type ConsolidationResult struct {
	BeliefsFormed         int64                  `json:"beliefs_formed"`
	BeliefsUpdated        int64                  `json:"beliefs_updated"`
	ObsProcessed          int64                  `json:"obs_processed"`
	ObsSuperseded         int64                  `json:"obs_superseded"`
	DurationMs            int64                  `json:"duration_ms"`
	ContradictionClusters []ContradictionCluster `json:"contradiction_clusters"`
}

type ContradictionCluster struct {
	Topic         string   `json:"topic"`
	Observations  []string `json:"observations"`
	RelationCount int64    `json:"relation_count"`
}

type Episode struct {
	Anchor        Observation   `json:"anchor"`
	Temporal      []Observation `json:"temporal"`
	Related       []Observation `json:"related"`
	TopicSiblings []Observation `json:"topic_siblings"`
	Beliefs       []Belief      `json:"beliefs"`
	Coherence     float64       `json:"coherence"`
}

// Rank helpers (slice 25 cols) — not serialized.
type ScoredObs struct {
	Obs   Observation
	Score float64
}

// MemSaveInput — parsed from MCP args (zod defaults pre-applied).
type MemSaveInput struct {
	Title         string
	Type          ObsType
	Content       string
	Verbatim      *string
	TopicKey      *string
	Scope         string
	Project       string
	SessionID     string
	Agent         *string
	PromptContext *string
	Privacy       PrivacyLevel
	CapturePrompt bool
}

type MemSearchInput struct {
	Query         string
	Project       *string
	Types         []ObsType
	Limit         int64 // default 10
	Scope         string
	ExpandEpisode bool
	Detail        string
	Room          *string // v0.7 — room-scoped post-filter
	Agent         *string // Fase 12 — metadata filter
	TopicKey      *string // Fase 12 — metadata filter
}

// v0.7 — ginapse:// navigation (OpenViking-inspired)

type RoomSummary struct {
	Room             string `json:"room"`
	URI              string `json:"uri"`
	Abstract         string `json:"abstract"` // L0
	ObservationCount int64  `json:"observation_count"`
}

type RoomListResult struct {
	Project       string        `json:"project"`
	URI           string        `json:"uri"`
	RoomCount     int64         `json:"room_count"`
	UnroomedCount int64         `json:"unroomed_count"`
	Rooms         []RoomSummary `json:"rooms"`
}

type RoomOverviewResult struct {
	Project          string          `json:"project"`
	Room             string          `json:"room"`
	URI              string          `json:"uri"`
	Found            bool            `json:"found"`
	Abstract         string          `json:"abstract"`
	Overview         string          `json:"overview"`
	ObservationCount int64           `json:"observation_count"`
	Observations     []CompactResult `json:"observations"`
}

type PlannedRound struct {
	Scope    string  `json:"scope"` // "room" | "project" | "all"
	Room     *string `json:"room"`
	Count    int64   `json:"count"`
	TopScore float64 `json:"top_score"`
}

type SearchPlannedResult struct {
	Query        string          `json:"query"`
	Project      *string         `json:"project"`
	ResolvedRoom *string         `json:"resolved_room"`
	Rounds       []PlannedRound  `json:"rounds"`
	Results      []CompactResult `json:"results"`
}

type MemUpdateInput struct {
	ID      string
	Title   *string
	Content *string
	// Verbatim mirrors TS: nil = absent. VerbatimSet=true marks a key that was
	// passed explicitly (possibly as undefined) — TS spreads it into the SQL
	// patch where better-sqlite3 binds undefined → NULL.
	Verbatim    *string
	VerbatimSet bool
	Type        *ObsType
}

type MemSessionSummaryInput struct {
	SessionID    string
	Project      string
	Goal         *string
	Discoveries  *string
	Accomplished *string
	NextSteps    *string
	Files        *string
	Summary      *string
}

type MemJudgeInput struct {
	WinnerID     string
	LoserID      string
	Reason       string
	RelationType string // default "supersedes"; schema strips → always default
}

type SessionStartResult struct {
	SessionID       string          `json:"session_id"`
	PreviousContext []CompactResult `json:"previous_context"`
}

type DoctorResult struct {
	Status           string     `json:"status"`
	Issues           []string   `json:"issues"`
	Stats            StoreStats `json:"stats"`
	Embedder         string     `json:"embedder"`
	HasRecentSession bool       `json:"has_recent_session"`
}

type MergeResult struct {
	Merged    int64  `json:"merged"`
	Canonical string `json:"canonical"`
}

type ProjectDetectResult struct {
	Project    string `json:"project"`
	Confidence string `json:"confidence"`
}

// DecayConfig / DECAY_PROFILES (types.ts)
type DecayConfig struct {
	BaseStability    float64
	AccessMultiplier float64
	ArchiveThreshold float64
}

var DecayProfiles = map[ObsType]DecayConfig{
	"architecture": {90, 2.0, 0.10},
	"decision":     {60, 1.8, 0.10},
	"bugfix":       {30, 1.2, 0.20},
	"learning":     {14, 1.5, 0.15},
	"config":       {180, 1.0, 0.05},
	"pattern":      {45, 1.6, 0.10},
	"discovery":    {21, 1.3, 0.20},
	"rationale":    {45, 1.5, 0.10},
	"episode":      {180, 1.2, 0.05},
}

var TopicFamilies = map[ObsType]string{
	"architecture": "architecture",
	"decision":     "decision",
	"bugfix":       "bug",
	"pattern":      "pattern",
	"config":       "config",
	"discovery":    "discovery",
	"learning":     "learning",
	"episode":      "episode",
}

// ─────────────────────────────────────────────
// Sync — src/core/types.ts (Fase 5: sync push/pull entre nodos)
// ─────────────────────────────────────────────

// VectorSyncStrategy — TS "re-embed" | "skip" | "shared-model".
type VectorSyncStrategy string

const (
	VectorSyncReEmbed     VectorSyncStrategy = "re-embed"
	VectorSyncSkip        VectorSyncStrategy = "skip"
	VectorSyncSharedModel VectorSyncStrategy = "shared-model"
)

// SyncManifest — what a node has (TS SyncManifest).
type SyncManifest struct {
	NodeID     string `json:"node_id"`
	LastSyncAt int64  `json:"last_sync_at"`
	ObsCount   int64  `json:"obs_count"`
	Checksum   string `json:"checksum"`
}

// DecayStateEntry — TS DecayStateEntry.
type DecayStateEntry struct {
	ObsID        string  `json:"obs_id"`
	Strength     float64 `json:"strength"`
	AccessCount  int64   `json:"access_count"`
	LastAccessed int64   `json:"last_accessed"`
}

// VectorSyncEntry — TS VectorSyncEntry (embeddings portable solo con
// shared-model; re-embed los deja vacíos y el receptor re-embedea).
type VectorSyncEntry struct {
	ObsID      string       `json:"obs_id"`
	Embeddings EmbeddingMap `json:"embeddings"`
	Embedder   string       `json:"embedder"`
}

// ConflictEntry — TS ConflictEntry.
type ConflictEntry struct {
	LocalID  string `json:"local_id"`
	RemoteID string `json:"remote_id"`
	Reason   string `json:"reason"`
}

// SyncChunk — the wire format between nodes (TS SyncChunk).
type SyncChunk struct {
	Manifest     SyncManifest       `json:"manifest"`
	Observations []Observation      `json:"observations"`
	Relations    []Relation         `json:"relations"`
	DecayState   []DecayStateEntry  `json:"decay_state"`
	Vectors      []VectorSyncEntry  `json:"vectors"`
	Strategy     VectorSyncStrategy `json:"strategy"`
}

// SyncResult — TS SyncResult.
type SyncResult struct {
	Imported  int64           `json:"imported"`
	Skipped   int64           `json:"skipped"`
	Conflicts []ConflictEntry `json:"conflicts"`
}

// ConflictResolution — TS ConflictResolution (interfaces.ts).
type ConflictResolution struct {
	Winner string       `json:"winner"` // "local" | "remote" | "merge"
	Reason string       `json:"reason"`
	Merged *Observation `json:"merged,omitempty"`
}
