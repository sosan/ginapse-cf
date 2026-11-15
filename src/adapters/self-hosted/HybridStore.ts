import type { IStore, IVectorStore, StoreStats, PreferencePattern, VectorQueryOpts } from "../../core/interfaces";
import type {
  Observation, Session, Relation,
  SearchResult, SearchOpts, SaveResult,
  EmbeddingMap, VectorMatch, ObsType, Belief,
} from "../../core/types";
import { ClickHouseStore } from "./ClickHouseStore";
import { ScyllaStore } from "./ScyllaStore";

// ─────────────────────────────────────────────
// HybridStore
//
// Routes operations to the right backend:
//
//   WRITES (high-frequency) → ScyllaDB
//     reinforce, updateDecay, archive, logSearch
//     session touches, sync cursors
//
//   READS + VECTORS → ClickHouse
//     save, update, delete, search, getById
//     vector insert/query, stats, relations
//     context, timeline, graph traversal
//
// Implements both IStore and IVectorStore so GinapseCore
// needs no changes — just swap the adapter.
// ─────────────────────────────────────────────

export class HybridStore implements IStore, IVectorStore {
  constructor(
    private ch: ClickHouseStore,
    private scylla: ScyllaStore,
  ) { }

  // ─────────────────────────────────────────────
  // IStore — reads → ClickHouse
  // ─────────────────────────────────────────────

  async save(obs: Observation): Promise<SaveResult> {
    const result = await this.ch.save(obs);
    // Initialize decay state in Scylla
    await this.scylla.updateDecay(obs.id, obs.strength, obs.last_accessed);
    return result;
  }

  async update(id: string, patch: Partial<Observation>): Promise<void> {
    await this.ch.update(id, patch);
    // Sync decay fields to Scylla if they changed
    if (patch.strength !== undefined || patch.last_accessed !== undefined) {
      const obs = await this.ch.getById(id);
      if (obs) await this.scylla.updateDecay(id, obs.strength, obs.last_accessed);
    }
  }

  // IStore.delete(id, hard)
  async delete(id: string, hard?: boolean): Promise<void>;
  // IVectorStore.delete(ids)
  async delete(ids: string[]): Promise<void>;
  // Implementation
  async delete(idOrIds: string | string[], hard = false): Promise<void> {
    if (Array.isArray(idOrIds)) {
      return this.ch.delete(idOrIds);
    }
    return this.ch.delete(idOrIds, hard);
  }

  async getAll(opts?: { project?: string; limit?: number }) { return this.ch.getAll(opts); }
  async search(query: string, opts: SearchOpts) { return this.ch.search(query, opts); }
  async saveSession(session: Session) { return this.ch.saveSession(session); }
  async updateSession(id: string, patch: Partial<Session>) { return this.ch.updateSession(id, patch); }
  async getSession(id: string) { return this.ch.getSession(id); }
  async touchSession(id: string, lastActivity: number) { return this.ch.touchSession(id, lastActivity); }
  async context(project: string, limit?: number) { return this.ch.context(project, limit); }
  async timeline(sessionId: string) { return this.ch.timeline(sessionId); }
  async saveRelation(relation: Relation) { return this.ch.saveRelation(relation); }
  async getRelations(obsId: string) { return this.ch.getRelations(obsId); }
  async updateRelationStrength(s: string, t: string, n: number) { return this.ch.updateRelationStrength(s, t, n); }
  async findRelation(s: string, t: string, type: string) { return this.ch.findRelation(s, t, type); }
  async updateRelation(r: Relation) { return this.ch.updateRelation(r); }
  async deleteRelation(s: string, t: string, type: string) { return this.ch.deleteRelation(s, t, type); }
  async findRelationsBetween(s: string, t: string) { return this.ch.findRelationsBetween(s, t); }
  async findByHash(hash: string, project: string, since: number) { return this.ch.findByHash(hash, project, since); }
  async findByTopicKey(k: string, p: string, s: string) { return this.ch.findByTopicKey(k, p, s); }
  async getWeak(threshold: number) { return this.ch.getWeak(threshold); }

  // getById — merges Scylla decay state into CH observation
  async getById(id: string): Promise<Observation | null> {
    const obs = await this.ch.getById(id);
    if (!obs) return null;

    // Overlay live decay state from Scylla (more up-to-date)
    const decay = await this.scylla.getDecayState(id);
    if (decay) {
      return {
        ...obs,
        strength: decay.strength,
        access_count: decay.access_count,
        last_accessed: decay.last_accessed,
        archived_at: decay.archived_at,
      };
    }
    return obs;
  }

  // ─────────────────────────────────────────────
  // IStore — writes → ScyllaDB
  // ─────────────────────────────────────────────

  // reinforce: the hottest path — called on every mem_search hit
  async reinforce(id: string): Promise<void> {
    const decay = await this.scylla.getDecayState(id);
    const currentStrength = decay?.strength ?? 1.0;
    await this.scylla.reinforce(id, currentStrength);
  }

  async updateDecay(id: string, strength: number, accessCount: number, lastAccessed: number): Promise<void> {
    // Write to Scylla immediately (low latency)
    await this.scylla.updateDecay(id, strength, lastAccessed);
    // Async write-through to ClickHouse for analytics (decay job reads CH)
    this.ch.update(id, { strength, access_count: accessCount, last_accessed: lastAccessed })
      .catch(err => console.error("[hybrid] CH decay sync failed:", err));
  }

  async archive(id: string): Promise<void> {
    await Promise.all([
      this.scylla.archive(id),
      this.ch.archive(id),
    ]);
  }

  // ── Preference patterns → Scylla ─────────────

  async logSearch(query: string, project: string, resultTypes: ObsType[]): Promise<void> {
    await this.scylla.logSearch(query, project, resultTypes);
  }

  async getPreferences(project: string, _since: number): Promise<PreferencePattern[]> {
    // Scylla has pre-aggregated counters — no since filter needed
    return this.scylla.getPreferences(project);
  }

  // ── v0.3 — Beliefs ──────────────────────────────
  // Delegated to ClickHouse (primary store for beliefs)

  async saveBelief(belief: Belief): Promise<void> {
    return this.ch.saveBelief(belief);
  }

  async updateBelief(id: string, patch: Partial<Belief>): Promise<void> {
    return this.ch.updateBelief(id, patch);
  }

  async getBelief(id: string): Promise<Belief | null> {
    return this.ch.getBelief(id);
  }

  async listBeliefs(project: string, minConfidence = 0): Promise<Belief[]> {
    return this.ch.listBeliefs(project, minConfidence);
  }

  async deleteBelief(id: string): Promise<void> {
    return this.ch.deleteBelief(id);
  }

  async getObsByRoom(room: string, project: string, limit?: number): Promise<Observation[]> {
    return this.ch.getObsByRoom(room, project, limit);
  }

  async markSuperseded(obsId: string, beliefId: string): Promise<void> {
    return this.ch.markSuperseded(obsId, beliefId);
  }

  async getByTimeRange(project: string, from: number, to: number): Promise<Observation[]> {
    return this.ch.getByTimeRange(project, from, to);
  }

  // ── Stats: merge from both ────────────────────

  async stats(project?: string): Promise<StoreStats> {
    return this.ch.stats(project);
  }

  // ─────────────────────────────────────────────
  // IVectorStore — all → ClickHouse
  // ─────────────────────────────────────────────

  async insert(id: string, embeddings: EmbeddingMap): Promise<void> { return this.ch.insert(id, embeddings); }
  async query(emb: number[], level: any, opts: VectorQueryOpts) { return this.ch.query(emb, level, opts); }
  async embedderVersion() { return this.ch.embedderVersion(); }
}
