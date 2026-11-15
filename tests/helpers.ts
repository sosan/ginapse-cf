import type { IStore, IVectorStore, IEmbedder, IScheduler, StoreStats, PreferencePattern, VectorQueryOpts, EmbedQueryOpts } from "../src/core/interfaces";
import type {
  Observation, Session, Relation, EmbeddingMap,
  SearchResult, SearchOpts, SaveResult, VectorMatch,
  ObsType, Belief,
} from "../src/core/types";
import { buildExcerpt } from "../src/core/utils";
import { GinapseCore } from "../src/core/ginapse";

// ─────────────────────────────────────────────
// InMemoryStore — fast, deterministic, no deps
// ─────────────────────────────────────────────

export class InMemoryStore implements IStore {
  observations = new Map<string, Observation>();
  sessions = new Map<string, Session>();
  relations: Relation[] = [];
  searchLog: Array<{ query: string; project: string; types: ObsType[] }> = [];

  async save(obs: Observation): Promise<SaveResult> {
    this.observations.set(obs.id, { ...obs });
    return { id: obs.id, status: "saved" };
  }

  async update(id: string, patch: Partial<Observation>): Promise<void> {
    const obs = this.observations.get(id);
    if (obs) this.observations.set(id, { ...obs, ...patch });
  }

  async delete(id: string, hard = false): Promise<void> {
    if (hard) {
      this.observations.delete(id);
    } else {
      await this.update(id, { deleted_at: Date.now() });
    }
  }

  async getById(id: string): Promise<Observation | null> {
    return this.observations.get(id) ?? null;
  }

  async getAll(opts?: { project?: string; limit?: number }): Promise<Observation[]> {
    let items = [...this.observations.values()].filter(o => !o.deleted_at);
    if (opts?.project) items = items.filter(o => o.project === opts.project);
    return items.slice(0, opts?.limit ?? 1000);
  }

  async search(query: string, opts: SearchOpts): Promise<SearchResult[]> {
    const q = query.toLowerCase();
    let items = [...this.observations.values()].filter(o =>
      !o.deleted_at &&
      (!opts.includeArchived ? !o.archived_at : true) &&
      (!opts.project ? true : o.project === opts.project) &&
      (o.title.toLowerCase().includes(q) || o.content.toLowerCase().includes(q))
    );
    return items.slice(0, opts.limit ?? 10).map(obs => ({
      obs,
      score: 1.0,
      excerpt: buildExcerpt(obs.content, 150),
      sources: ["fts5" as const],
    }));
  }

  async saveSession(session: Session): Promise<void> { this.sessions.set(session.id, session); }
  async updateSession(id: string, p: Partial<Session>) { const s = this.sessions.get(id); if (s) this.sessions.set(id, { ...s, ...p }); }
  async getSession(id: string): Promise<Session | null> { return this.sessions.get(id) ?? null; }

  async context(project: string, limit = 20): Promise<Observation[]> {
    return [...this.observations.values()]
      .filter(o => o.project === project && !o.deleted_at && !o.archived_at)
      .sort((a, b) => b.created_at - a.created_at)
      .slice(0, limit);
  }

  async timeline(sessionId: string): Promise<Observation[]> {
    return [...this.observations.values()]
      .filter(o => o.session_id === sessionId && !o.deleted_at)
      .sort((a, b) => a.created_at - b.created_at);
  }

  async saveRelation(relation: Relation): Promise<void> {
    const exists = this.relations.findIndex(
      r => r.source_id === relation.source_id && r.target_id === relation.target_id && r.type === relation.type
    );
    if (exists >= 0) this.relations[exists] = relation;
    else this.relations.push(relation);
  }

  async getRelations(obsId: string): Promise<Relation[]> {
    return this.relations.filter(r => r.source_id === obsId || r.target_id === obsId);
  }

  async updateRelationStrength(sourceId: string, targetId: string, strength: number): Promise<void> {
    const r = this.relations.find(r => r.source_id === sourceId && r.target_id === targetId);
    if (r) r.strength = strength;
  }

  async findRelation(sourceId: string, targetId: string, type: string): Promise<Relation | null> {
    return this.relations.find(
      r => r.source_id === sourceId && r.target_id === targetId && r.type === type
    ) ?? null;
  }

  async updateRelation(relation: Relation): Promise<void> {
    await this.saveRelation(relation);
  }

  async deleteRelation(sourceId: string, targetId: string, type: string): Promise<void> {
    this.relations = this.relations.filter(
      r => !(r.source_id === sourceId && r.target_id === targetId && r.type === type)
    );
  }

  async findRelationsBetween(sourceId: string, targetId: string): Promise<Relation[]> {
    return this.relations.filter(
      r => (r.source_id === sourceId && r.target_id === targetId)
        || (r.source_id === targetId && r.target_id === sourceId)
    );
  }

  async updateDecay(id: string, strength: number, accessCount: number, lastAccessed: number): Promise<void> {
    await this.update(id, { strength, access_count: accessCount, last_accessed: lastAccessed });
  }

  async archive(id: string): Promise<void> {
    await this.update(id, { archived_at: Date.now() });
  }

  async getWeak(threshold: number): Promise<Observation[]> {
    return [...this.observations.values()].filter(o => o.strength < threshold && !o.deleted_at && !o.archived_at && !o.pinned);
  }

  async reinforce(id: string): Promise<void> {
    const obs = this.observations.get(id);
    if (obs) await this.update(id, {
      access_count: obs.access_count + 1,
      last_accessed: Date.now(),
      strength: Math.min(1.0, obs.strength + 0.05),
    });
  }

  async findByHash(hash: string, project: string, since: number): Promise<Observation | null> {
    return [...this.observations.values()].find(
      o => o.content_hash === hash && o.project === project && o.created_at > since && !o.deleted_at
    ) ?? null;
  }

  async findByTopicKey(topicKey: string, project: string, scope: string): Promise<Observation | null> {
    return [...this.observations.values()].find(
      o => o.topic_key === topicKey && o.project === project && o.scope === scope && !o.deleted_at
    ) ?? null;
  }

  async stats(project?: string): Promise<StoreStats> {
    const items = [...this.observations.values()].filter(o =>
      !o.deleted_at && (!project || o.project === project)
    );
    const byType = {} as Record<ObsType, number>;
    const byProject = {} as Record<string, number>;
    for (const o of items) {
      byType[o.type] = (byType[o.type] ?? 0) + 1;
      byProject[o.project] = (byProject[o.project] ?? 0) + 1;
    }
    return {
      total_observations: items.length,
      by_type: byType,
      by_project: byProject,
      archived: [...this.observations.values()].filter(o => o.archived_at).length,
      deleted: 0,
      avg_strength: items.reduce((s, o) => s + o.strength, 0) / Math.max(items.length, 1),
      total_sessions: this.sessions.size,
      total_relations: this.relations.length,
    };
  }

  async logSearch(query: string, project: string, resultTypes: ObsType[]): Promise<void> {
    this.searchLog.push({ query, project, types: resultTypes });
  }

  async getPreferences(project: string, _since: number): Promise<PreferencePattern[]> {
    const counts = new Map<string, number>();
    for (const log of this.searchLog.filter(l => l.project === project)) {
      const key = log.types[0] ?? "discovery";
      counts.set(key, (counts.get(key) ?? 0) + 1);
    }
    return [...counts.entries()].map(([type, count]) => ({
      obs_type: type as ObsType,
      topic_family: type,
      access_count: count,
    }));
  }

  // ── Belief methods (v0.3) ──────────────────────
  beliefs: Belief[] = [];
  private _beliefIdCounter = 0;

  async saveBelief(belief: Belief): Promise<void> {
    this.beliefs.push({ ...belief });
  }

  async updateBelief(id: string, patch: Partial<Belief>): Promise<void> {
    const idx = this.beliefs.findIndex(b => b.id === id);
    if (idx >= 0) {
      this.beliefs[idx] = { ...this.beliefs[idx], ...patch, id };
    }
  }

  async getBelief(id: string): Promise<Belief | null> {
    return this.beliefs.find(b => b.id === id && !b.deleted_at) ?? null;
  }

  async listBeliefs(project: string, minConfidence = 0): Promise<Belief[]> {
    return this.beliefs
      .filter(b => b.project === project && b.confidence >= minConfidence && !b.deleted_at)
      .sort((a, b) => b.confidence - a.confidence);
  }

  async deleteBelief(id: string): Promise<void> {
    const b = this.beliefs.find(b => b.id === id);
    if (b) b.deleted_at = Date.now();
  }

  async getObsByRoom(room: string, project: string, limit = 50): Promise<Observation[]> {
    return [...this.observations.values()]
      .filter(o => o.room === room && o.project === project && !o.deleted_at && !o.archived_at)
      .sort((a, b) => b.created_at - a.created_at)
      .slice(0, limit);
  }

  async markSuperseded(obsId: string, beliefId: string): Promise<void> {
    const o = this.observations.get(obsId);
    if (o) (o as any).superseded_by = beliefId;
  }

  async getByTimeRange(project: string, from: number, to: number): Promise<Observation[]> {
    return [...this.observations.values()]
      .filter(o => o.project === project && o.created_at >= from && o.created_at <= to && !o.deleted_at)
      .sort((a, b) => a.created_at - b.created_at);
  }

  async getContradictions(obsId: string): Promise<Relation[]> {
    return this.relations.filter(r =>
      (r.source_id === obsId || r.target_id === obsId) && r.type === "contradicts"
    );
  }

  async touchSession(id: string, lastActivity: number): Promise<boolean> {
    const s = this.sessions.get(id);
    if (!s) return false;
    this.sessions.set(id, { ...s, last_activity: lastActivity });
    return true;
  }
}

// ─────────────────────────────────────────────
// InMemoryVectorStore — cosine sim on real vectors
// ─────────────────────────────────────────────

export class InMemoryVectorStore implements IVectorStore {
  private store = new Map<string, { obs_id: string; level: string; vector: number[] }>();

  async insert(id: string, embeddings: EmbeddingMap): Promise<void> {
    for (const level of ["root", "wing", "room", "drawer"] as const) {
      this.store.set(`${id}_${level}`, { obs_id: id, level, vector: embeddings[level] });
    }
  }

  async query(embedding: number[], level: string, opts: VectorQueryOpts): Promise<VectorMatch[]> {
    const results: VectorMatch[] = [];
    for (const [, entry] of this.store) {
      if (entry.level !== level) continue;
      const score = cosineSim(embedding, entry.vector);
      if (opts.threshold === undefined || score >= opts.threshold) {
        results.push({ id: entry.obs_id, score });
      }
    }
    return results.sort((a, b) => b.score - a.score).slice(0, opts.topK);
  }

  async delete(ids: string[]): Promise<void> {
    for (const id of ids) {
      for (const level of ["root", "wing", "room", "drawer"]) {
        this.store.delete(`${id}_${level}`);
      }
    }
  }

  async embedderVersion(): Promise<string> { return "in-memory/test"; }
}

function cosineSim(a: number[], b: number[]): number {
  if (a.length !== b.length || a.length === 0) return 0;
  let dot = 0, na = 0, nb = 0;
  for (let i = 0; i < a.length; i++) {
    dot += a[i] * b[i];
    na += a[i] * a[i];
    nb += b[i] * b[i];
  }
  return dot / (Math.sqrt(na) * Math.sqrt(nb) + 1e-8);
}

// ─────────────────────────────────────────────
// DeterministicEmbedder — no network, reproducible
// Maps text to a fixed vector based on char codes
// ─────────────────────────────────────────────

export class DeterministicEmbedder implements IEmbedder {
  private dims: number;

  constructor(dims = 16) { this.dims = dims; }

  async embed(obs: Observation): Promise<EmbeddingMap> {
    return {
      root: this._encode(obs.title + obs.content + obs.project),
      wing: this._encode(obs.project + obs.type),
      room: this._encode(obs.room ?? obs.type),
      drawer: this._encode(obs.content + (obs.verbatim ?? "")),
    };
  }

  async embedQuery(text: string, _opts?: EmbedQueryOpts): Promise<number[]> {
    return this._encode(text);
  }

  modelId(): string { return "deterministic/test"; }
  dimensions(): number { return this.dims; }

  private _encode(text: string): number[] {
    const vec = new Array<number>(this.dims).fill(0);
    for (let i = 0; i < text.length; i++) {
      vec[i % this.dims] += text.charCodeAt(i) / 1000;
    }
    const norm = Math.sqrt(vec.reduce((s, v) => s + v * v, 0)) || 1;
    return vec.map(v => v / norm);
  }
}

// ─────────────────────────────────────────────
// SyncScheduler — collects scheduled fns for testing
// ─────────────────────────────────────────────

export class SyncScheduler implements IScheduler {
  private queue: Array<() => Promise<void>> = [];

  schedule(fn: () => Promise<void>): void {
    this.queue.push(fn);
  }

  // Call in tests to flush all scheduled work
  async flush(): Promise<void> {
    const pending = this.queue.splice(0);
    await Promise.all(pending.map(fn => fn().catch(console.error)));
  }
}

// ─────────────────────────────────────────────
// Factory — builds GinapseCore with test doubles
// ─────────────────────────────────────────────

export function buildTestCore(dims = 16) {
  const store = new InMemoryStore();
  const vectors = new InMemoryVectorStore();
  const embedder = new DeterministicEmbedder(dims);
  const scheduler = new SyncScheduler();
  const core = new GinapseCore(store, vectors, embedder, scheduler);
  return { core, store, vectors, embedder, scheduler };
}

// ─────────────────────────────────────────────
// Fixture builder
// ─────────────────────────────────────────────

let _seq = 0;
export function makeObsInput(overrides: Partial<{
  title: string; type: string; content: string;
  project: string; session_id: string; topic_key: string;
}> = {}) {
  _seq++;
  return {
    title: overrides.title ?? `Test observation ${_seq}`,
    type: overrides.type ?? "discovery",
    content: overrides.content ?? `Content for test ${_seq}. What: something. Why: testing. Where: here. Learned: nothing.`,
    project: overrides.project ?? "test-project",
    session_id: overrides.session_id ?? "session-001",
    topic_key: overrides.topic_key ?? undefined,
  } as any;
}
