import type {
  Observation, Session, Relation, GraphNode,
  EmbeddingMap, VectorMatch,
  SearchOpts, SearchResult,
  SyncChunk, SyncManifest, SyncResult, VectorSyncStrategy,
  DecayStateEntry, EvalDataset, EvalResult,
  SaveResult, MemSaveInput, MemSearchInput, MemUpdateInput,
  GraphOpts, EvalQuestion, ObsType,
  Belief,
} from "./types";

// ─────────────────────────────────────────────
// IStore — relational + FTS storage
// Every adapter (D1, SQLite, Postgres) implements this
// ─────────────────────────────────────────────

export interface IStore {
  // Observations
  save(obs: Observation): Promise<SaveResult>;
  update(id: string, patch: Partial<Observation>): Promise<void>;
  delete(id: string, hard?: boolean): Promise<void>;
  getById(id: string): Promise<Observation | null>;
  getAll(opts?: { project?: string; limit?: number }): Promise<Observation[]>;

  // FTS5 / full-text keyword search
  search(query: string, opts: SearchOpts): Promise<SearchResult[]>;

  // Session lifecycle
  saveSession(session: Session): Promise<void>;
  updateSession(id: string, patch: Partial<Session>): Promise<void>;
  getSession(id: string): Promise<Session | null>;

  // Context injection
  context(project: string, limit?: number): Promise<Observation[]>;
  timeline(sessionId: string): Promise<Observation[]>;

  // Relations (graph layer)
  saveRelation(relation: Relation): Promise<void>;
  getRelations(obsId: string): Promise<Relation[]>;
  updateRelationStrength(sourceId: string, targetId: string, strength: number): Promise<void>;
  findRelation(sourceId: string, targetId: string, type: string): Promise<Relation | null>;
  updateRelation(relation: Relation): Promise<void>;
  deleteRelation(sourceId: string, targetId: string, type: string): Promise<void>;
  findRelationsBetween(sourceId: string, targetId: string): Promise<Relation[]>;

  // Decay
  updateDecay(id: string, strength: number, accessCount: number, lastAccessed: number): Promise<void>;
  archive(id: string): Promise<void>;
  getWeak(threshold: number): Promise<Observation[]>;
  reinforce(id: string): Promise<void>;

  // Hygiene
  findByHash(hash: string, project: string, since: number): Promise<Observation | null>;
  findByTopicKey(topicKey: string, project: string, scope: string): Promise<Observation | null>;

  // Stats
  stats(project?: string): Promise<StoreStats>;

  // Search access log (preference patterns)
  logSearch(query: string, project: string, resultTypes: ObsType[]): Promise<void>;
  getPreferences(project: string, since: number): Promise<PreferencePattern[]>;

  // v0.3 — Beliefs
  saveBelief(belief: Belief): Promise<void>;
  updateBelief(id: string, patch: Partial<Belief>): Promise<void>;
  getBelief(id: string): Promise<Belief | null>;
  listBeliefs(project: string, minConfidence?: number): Promise<Belief[]>;
  deleteBelief(id: string): Promise<void>;

  // v0.3 — Consolidation support
  getObsByRoom(room: string, project: string, limit?: number): Promise<Observation[]>;
  markSuperseded(obsId: string, beliefId: string): Promise<void>;

  // v0.3 — Episode queries
  getByTimeRange(project: string, from: number, to: number): Promise<Observation[]>;

  // v0.4 — Contradiction queries (optional, implemented by stores that support it)
  getContradictions?(obsId: string): Promise<Relation[]>;

  // v0.6 — Session keep-alive
  touchSession(id: string, lastActivity: number): Promise<boolean>;
}

// ─────────────────────────────────────────────
// IVectorStore — semantic search layer
// Vectorize, ChromaDB, LanceDB, Qdrant, pgvector
// ─────────────────────────────────────────────

export interface IVectorStore {
  // Insert embeddings for all palace levels
  insert(id: string, embeddings: EmbeddingMap): Promise<void>;

  // Query a specific palace level
  query(
    embedding: number[],
    level: "root" | "wing" | "room" | "drawer",
    opts: VectorQueryOpts
  ): Promise<VectorMatch[]>;

  // Cleanup
  delete(ids: string[]): Promise<void>;

  // Which embedder generated the stored vectors
  embedderVersion(): Promise<string>;
}

// ─────────────────────────────────────────────
// IEmbedder — generates EmbeddingMap from an observation
// Workers AI, Ollama, OpenAI, json2vec
// ─────────────────────────────────────────────

export interface IEmbedder {
  embed(obs: Observation): Promise<EmbeddingMap>;
  embedQuery(text: string, opts?: EmbedQueryOpts): Promise<number[]>;
  modelId(): string;         // for sync compatibility checks
  dimensions(): number;      // vector dimensions
}

// ─────────────────────────────────────────────
// IScheduler — fire-and-forget async work
// ctx.waitUntil (CF), Promise (local), queue (self-hosted)
// ─────────────────────────────────────────────

export interface IScheduler {
  schedule(fn: () => Promise<void>): void;
}

// ─────────────────────────────────────────────
// ISyncable — extends IStore with sync capabilities
// ─────────────────────────────────────────────

export interface ISyncable extends IStore {
  manifest(): Promise<SyncManifest>;
  exportChunk(since: number, strategy: VectorSyncStrategy): Promise<SyncChunk>;
  importChunk(chunk: SyncChunk): Promise<SyncResult>;
  resolveConflict(local: Observation, remote: Observation): Promise<ConflictResolution>;
}

// ─────────────────────────────────────────────
// IEvaluator — measures retrieval quality
// ─────────────────────────────────────────────

export interface IEvaluator {
  generateDataset(store: IStore, opts: EvalDatasetOpts): Promise<EvalDataset>;
  run(dataset: EvalDataset, strategies: Record<string, SearchStrategy>): Promise<EvalResult[]>;
  compare(results: EvalResult[]): EvalComparison;
}

// ─────────────────────────────────────────────
// Supporting types for interfaces
// ─────────────────────────────────────────────

export interface VectorQueryOpts {
  topK: number;
  threshold?: number;  // minimum similarity score
  filter?: Record<string, unknown>;
  returnMetadata?: boolean;
}

export interface EmbedQueryOpts {
  pruned?: string[];  // json2vec zero-shot ablation
  level?: "root" | "wing" | "room" | "drawer";
}

export interface StoreStats {
  total_observations: number;
  by_type: Record<ObsType, number>;
  by_project: Record<string, number>;
  archived: number;
  deleted: number;
  avg_strength: number;
  total_sessions: number;
  total_relations: number;
  pinned_count?: number;
  avg_saliency?: number;
  reinforced_count?: number;
}

export interface PreferencePattern {
  obs_type: ObsType;
  topic_family: string;
  access_count: number;
}

export interface ConflictResolution {
  winner: "local" | "remote" | "merge";
  merged?: Partial<Observation>;
  reason: string;
}

export interface EvalDatasetOpts {
  limit?: number;
  embedder: string;
}

export type SearchStrategy = (query: string, project: string) => Promise<SearchResult[]>;

export interface EvalComparison {
  winner: string;
  delta_recall: Record<string, number>;
  summary: string;
}
