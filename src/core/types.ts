// ─────────────────────────────────────────────
// Domain types
// ─────────────────────────────────────────────

export type ObsType =
  | "bugfix"
  | "architecture"
  | "decision"
  | "pattern"
  | "config"
  | "discovery"
  | "learning"
  | "rationale";

export type PrivacyLevel = "public" | "local" | "session" | "redacted";

// v0.6 — Progressive content detail levels
export type ObservationDetail = "L0" | "L1" | "L2";

export type RelationType =
  | "supersedes"
  | "contradicts"
  | "extends"
  | "related"
  | "caused_by"
  | "rationale_for";

// v0.5 — Edge provenance
export type RelationProvenance =
  | "USER"
  | "EXTRACTED"
  | "INFERRED"
  | "AMBIGUOUS";

export const PROVENANCE_CONFIDENCE_FLOOR: Record<RelationProvenance, number> = {
  USER: 1.0,
  EXTRACTED: 0.90,
  INFERRED: 0.70,
  AMBIGUOUS: 0.40,
};

export type VectorSyncStrategy = "re-embed" | "skip" | "shared-model";

// ─────────────────────────────────────────────
// Observation — the core unit of memory
// ─────────────────────────────────────────────

export interface Observation {
  id:             string;
  title:          string;
  type:           ObsType;
  content:        string;       // What/Why/Where/Learned (agent-curated summary)
  verbatim:       string | null; // original output, code, decision (MemPalace layer)
  topic_key:      string | null; // "architecture/auth-model" — enables upserts
  scope:          "project" | "personal";
  project:        string;        // wing in palace terms
  room:           string | null; // topic_key family: architecture/*, bug/*, ...
  session_id:     string;
  agent:          string | null;
  prompt_context: string | null;
  privacy:        PrivacyLevel;
  content_hash:   string;

  // Decay state (Ebbinghaus)
  strength:       number;        // 0.0–1.0, starts at 1.0
  access_count:   number;
  last_accessed:  number;
  archived_at:    number | null; // strength below threshold → archived, not deleted

  // Saliency (v0.2)
  saliency:           number;
  pinned:             boolean;
  relation_degree:    number;
  contradiction_count: number;
  project_centrality:  number;

  // Semantic dedup (v0.2)
  evidence_count:     number;
  merged_from:        string | null;

  // Hygiene
  duplicate_count: number;
  revision_count:  number;
  last_seen_at:    number | null;
  deleted_at:      number | null; // soft delete

  created_at:     number;
  updated_at:     number;

  // v0.3 — Belief consolidation
  superseded_by: string | null;  // belief_id that consolidates this observation
}

// ─────────────────────────────────────────────
// Belief — stable conclusion from observation cluster
// ─────────────────────────────────────────────

export interface Belief {
  id:              string;
  project:         string;
  statement:       string;     // "We use RS256 for JWT signing"
  confidence:      number;     // 0.0–1.0
  evidence_ids:    string[];   // observation IDs that support this
  contradicted_by: string[];   // observation IDs that contradict this
  pinned:          boolean;
  created_at:      number;
  updated_at:      number;
  deleted_at:      number | null;
}

// ─────────────────────────────────────────────
// Episode — coherent narrative around a search anchor
// ─────────────────────────────────────────────

export interface Episode {
  anchor:          Observation;   // primary search hit
  temporal:        Observation[]; // same session + nearby time
  related:         Observation[]; // graph neighbors (BFS depth 2)
  topic_siblings:  Observation[]; // same room/topic_key family
  beliefs:         Belief[];      // active beliefs for this period
  coherence:       number;        // 0.0–1.0, episode quality score
}

// v0.5 — Cognitive architecture types

export interface TopicNode {
  room:           string;
  obs_count:      number;
  frequency:      number;   // obs_in_room / total_project_obs
  centrality:     number;   // room-level PageRank or frequency fallback
  avg_saliency:   number;
  belief_count:   number;
  last_activity:  number;
}

export interface RoomTopology {
  room:           string;
  frequency:      number;
  centrality:     number;
  obs_count:      number;
  belief_count:   number;
}

// ─────────────────────────────────────────────
// Session
// ─────────────────────────────────────────────

export interface Session {
  id:          string;
  project:     string;
  agent:       string | null;
  summary:     string | null;
  goal:        string | null;
  discoveries: string | null;
  accomplished: string | null;
  next_steps:  string | null;
  files:       string | null;
  started_at:  number;
  ended_at:    number | null;
  // v0.3 — episodic backbone
  beliefs_formed: string[];   // belief IDs formed from this session
  episode_id:    string | null; // canonical episode for this session

  // v0.6 — Session compression + keep-alive
  archived_at?:     number | null;
  compressed_blob?: string | null;
  last_activity?:   number | null; // updated on keep-alive; drives session timeout
}

// ─────────────────────────────────────────────
// Graph — relations between observations
// ─────────────────────────────────────────────

export interface Relation {
  source_id:  string;
  target_id:  string;
  type:       RelationType;
  strength:   number;   // semantic/graph strength
  evidence:   string;
  created_at: number;
  // v0.5 — Edge provenance
  // Optional at type level for backward-compatible tests/imports; stores backfill defaults.
  provenance?: RelationProvenance;
  confidence?: number;   // 0.0–1.0
  extractor?:  string | null;
}

export interface GraphNode {
  obs:       Observation;
  relations: Relation[];
}

// ─────────────────────────────────────────────
// Embeddings — one per palace level
// ─────────────────────────────────────────────

export interface EmbeddingMap {
  root:    number[];   // global similarity
  wing:    number[];   // project/identity scope
  room:    number[];   // topic family scope
  drawer:  number[];   // content/semantic scope
}

export interface VectorMatch {
  id:       string;
  score:    number;
  metadata?: Record<string, unknown>;
}

// ─────────────────────────────────────────────
// Search
// ─────────────────────────────────────────────

export interface SearchOpts {
  project?:        string;
  scope?:          "project" | "personal" | "all";
  types?:          ObsType[];
  includeArchived?: boolean;
  limit?:          number;
  since?:          number;
}

export interface SearchResult {
  obs:     Observation;
  score:   number;
  excerpt: string;
  sources: ("fts5" | "semantic" | "temporal" | "preference" | "centrality")[];
}

// ─────────────────────────────────────────────
// Sync
// ─────────────────────────────────────────────

export interface SyncManifest {
  node_id:      string;
  last_sync_at: number;
  obs_count:    number;
  checksum:     string;
}

export interface SyncChunk {
  manifest:     SyncManifest;
  observations: Observation[];
  relations:    Relation[];
  decay_state:  DecayStateEntry[];
  vectors:      VectorSyncEntry[];
  strategy:     VectorSyncStrategy;
}

export interface SyncResult {
  imported:  number;
  skipped:   number;
  conflicts: ConflictEntry[];
}

export interface DecayStateEntry {
  obs_id:       string;
  strength:     number;
  access_count: number;
  last_accessed: number;
}

export interface VectorSyncEntry {
  obs_id:    string;
  embeddings: EmbeddingMap;
  embedder:  string; // which model generated these
}

export interface ConflictEntry {
  local_id:  string;
  remote_id: string;
  reason:    string;
}

// ─────────────────────────────────────────────
// Decay config per ObsType
// ─────────────────────────────────────────────

export interface DecayConfig {
  base_stability:    number; // days to reach 0.5 strength with no access
  access_multiplier: number; // how much each access boosts stability
  archive_threshold: number; // strength below this → archive
}

export const DECAY_PROFILES: Record<ObsType, DecayConfig> = {
  architecture: { base_stability: 90,  access_multiplier: 2.0, archive_threshold: 0.10 },
  decision:     { base_stability: 60,  access_multiplier: 1.8, archive_threshold: 0.10 },
  bugfix:       { base_stability: 30,  access_multiplier: 1.2, archive_threshold: 0.20 },
  learning:     { base_stability: 14,  access_multiplier: 1.5, archive_threshold: 0.15 },
  config:       { base_stability: 180, access_multiplier: 1.0, archive_threshold: 0.05 },
  pattern:      { base_stability: 45,  access_multiplier: 1.6, archive_threshold: 0.10 },
  discovery:    { base_stability: 21,  access_multiplier: 1.3, archive_threshold: 0.20 },
  rationale:    { base_stability: 45,  access_multiplier: 1.5, archive_threshold: 0.10 },
};

// ─────────────────────────────────────────────
// Eval
// ─────────────────────────────────────────────

export interface EvalQuestion {
  query:       string;
  expected_id: string;
  project:     string;
  difficulty:  "easy" | "medium" | "hard";
  obs_type:    ObsType;
}

export interface EvalDataset {
  questions:    EvalQuestion[];
  generated_at: number;
  obs_count:    number;
  embedder:     string;
}

export interface EvalResult {
  strategy:     string;
  recall_at_5:  number;
  recall_at_10: number;
  by_difficulty: Record<string, number>;
  by_type:       Record<string, number>;
  latency_ms:    number;
}

// ─────────────────────────────────────────────
// MCP tool inputs
// ─────────────────────────────────────────────

export interface MemSaveInput {
  title:          string;
  type:           ObsType;
  content:        string;
  verbatim?:      string;
  topic_key?:     string;
  scope?:         "project" | "personal";
  project:        string;
  session_id:     string;
  agent?:         string;
  prompt_context?: string;
  privacy?:       PrivacyLevel;
  capture_prompt?: boolean;
  skip_dedup?:    boolean;  // bypass semantic dedup for imports/sync
  // v0.5 — Rationale
  rationale?:        string | string[];
  extract_rationale?: boolean;
}

export interface MemSearchInput {
  query:          string;
  project?:       string;
  types?:         ObsType[];
  limit?:         number;
  scope?:         "project" | "personal" | "all";
  expand_episode?: boolean;  // v0.3: returns Episode instead of flat CompactResult[]
  // v0.6 — Progressive loading
  detail?:        ObservationDetail;
  // v0.7 — Room-scoped search (OpenViking directory-scoped retrieval)
  room?:          string;
}

export interface MemGetObservationInput {
  id:       string;
  // v0.6 — Progressive loading (defaults to L0)
  detail?:  ObservationDetail;
}

export interface MemContextInput {
  project: string;
  limit?:  number;
  // v0.6 — Progressive loading (defaults to L2 for high-level overview)
  detail?: ObservationDetail;
}

export interface MemUpdateInput {
  id:       string;
  title?:   string;
  content?: string;
  verbatim?: string;
  type?:    ObsType;
}

export interface GraphOpts {
  maxDepth:         number;
  minStrength:      number;
  types?:           RelationType[];
  includeArchived?: boolean;
  // v0.5 — provenance filtering
  minConfidence?:      number;
  allowedProvenance?:  RelationProvenance[];
  excludeAmbiguous?:   boolean;
}

export interface SaveResult {
  id:     string;
  status: "saved" | "updated" | "duplicate" | "archived";
}

// ─────────────────────────────────────────────
// AgentContext — runtime context for agent operations
// Used by Cloudflare DurableObjectWorkingMemory and InMemoryWorkingMemory
// ─────────────────────────────────────────────

export interface AgentContext {
  agentId:    string;
  project:    string;
  sessionId:  string;
  startedAt:  number;
  last_active?: number; // optional, set by InMemoryWorkingMemory on updates
}

// ─────────────────────────────────────────────
// Semantic deduplication
// ─────────────────────────────────────────────

export type DedupeAction = "create" | "reinforce" | "skip";

export interface DedupeResult {
  action: DedupeAction;
  existing_id?: string;
  similarity?: number;
  threshold?: number;
}

export const SEMANTIC_DEDUP_THRESHOLDS: Record<ObsType, number> = {
  bugfix:       0.80,
  architecture: 0.85,
  decision:     0.90,
  pattern:      0.85,
  config:       0.90,
  discovery:    0.80,
  learning:     0.75,
  rationale:    0.80,
};

// ─────────────────────────────────────────────
// v0.3 — Consolidation
// ─────────────────────────────────────────────

export interface ConsolidationResult {
  beliefs_formed:  number;
  beliefs_updated: number;
  obs_processed:   number;
  obs_superseded:  number;
  duration_ms:     number;
  contradiction_clusters?: ContradictionCluster[];
}

// ─────────────────────────────────────────────
// v0.4 — Contradiction clusters
// A set of 2+ observations in the same room connected by "contradicts" relations.
// ─────────────────────────────────────────────

export interface ContradictionCluster {
  topic:        string;       // room/topic
  observations: string[];     // observation IDs in the cluster
  relation_count: number;     // number of contradicts relations
}
