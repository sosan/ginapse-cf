import type { ISyncable, IStore, IVectorStore, IEmbedder, ConflictResolution } from "../core/interfaces";
import type {
  Observation, Relation, Session, Belief,
  SyncChunk, SyncManifest, SyncResult,
  SearchResult, SearchOpts, SaveResult,
  DecayStateEntry, VectorSyncEntry,
  VectorSyncStrategy, ObsType,
} from "../core/types";
import type { StoreStats, PreferencePattern } from "../core/interfaces";
import { hashObservation } from "../core/utils";

// ─────────────────────────────────────────────
// SyncableStore — wraps any IStore with sync capability
// Handles the hard problem: vector compatibility across embedders
// ─────────────────────────────────────────────

export class SyncableStore implements ISyncable {
  private nodeId: string;

  constructor(
    private store: IStore,
    private vectors: IVectorStore,
    private embedder: IEmbedder,
    nodeId?: string,
  ) {
    // Node ID: stable identifier for this instance (local or cloud)
    this.nodeId = nodeId ?? generateNodeId();
  }

  // ── Manifest — what this node has ────────────────────────────────

  async manifest(): Promise<SyncManifest> {
    const stats = await this.store.stats();
    const checksum = await this._computeChecksum();

    return {
      node_id: this.nodeId,
      last_sync_at: await this._getLastSyncAt(),
      obs_count: stats.total_observations,
      checksum,
    };
  }

  // ── Export — pack everything since last sync ──────────────────────

  async exportChunk(since: number, strategy: VectorSyncStrategy): Promise<SyncChunk> {
    const observations = await this.store.getAll({ limit: 5000 });
    const newObs = observations.filter(o => o.updated_at > since && !o.deleted_at);

    // Build decay state entries
    const decay_state: DecayStateEntry[] = newObs.map(o => ({
      obs_id: o.id,
      strength: o.strength,
      access_count: o.access_count,
      last_accessed: o.last_accessed,
    }));

    // Vectors — strategy-dependent
    const vectors: VectorSyncEntry[] = [];

    if (strategy === "shared-model") {
      // Both nodes use same embedder model — vectors are portable
      // We include them; receiver can use directly without re-embedding
      // Note: in practice, caller would need to read vectors from store
      // For now, signal that re-embed is safe to skip
      for (const obs of newObs) {
        vectors.push({
          obs_id: obs.id,
          embeddings: { root: [], wing: [], room: [], drawer: [] }, // placeholder
          embedder: this.embedder.modelId(),
        });
      }
    }
    // strategy === "re-embed": receiver re-embeds from text (default safe path)
    // strategy === "skip": no vector sync — semantic search local only

    // Relations involving new obs
    const relations: Relation[] = [];
    for (const obs of newObs) {
      const rels = await this.store.getRelations(obs.id);
      relations.push(...rels);
    }

    return {
      manifest: await this.manifest(),
      observations: newObs,
      relations,
      decay_state,
      vectors,
      strategy,
    };
  }

  // ── Import — receive chunk from another node ──────────────────────

  async importChunk(chunk: SyncChunk): Promise<SyncResult> {
    let imported = 0;
    let skipped = 0;
    const conflicts: SyncResult["conflicts"] = [];

    for (const remote of chunk.observations) {
      const local = await this.store.getById(remote.id);

      if (!local) {
        // New observation — import directly
        await this.store.save(remote);
        await this._syncVectors(remote, chunk);
        imported++;
        continue;
      }

      // Both nodes have this observation — detect conflict
      if (local.content_hash === remote.content_hash) {
        // Identical content — just sync decay state
        const decayEntry = chunk.decay_state.find(d => d.obs_id === remote.id);
        if (decayEntry) {
          // Take the higher access_count (union of accesses)
          const mergedAccess = Math.max(local.access_count, decayEntry.access_count);
          const mergedStrength = Math.max(local.strength, decayEntry.strength);
          await this.store.updateDecay(local.id, mergedStrength, mergedAccess, Date.now());
        }
        skipped++;
        continue;
      }

      // Content differs — resolve conflict
      const resolution = await this.resolveConflict(local, remote);

      if (resolution.winner === "remote") {
        await this.store.update(local.id, { ...remote, updated_at: Date.now() });
        await this._syncVectors(remote, chunk);
        imported++;
      } else if (resolution.winner === "merge" && resolution.merged) {
        await this.store.update(local.id, { ...resolution.merged, updated_at: Date.now() });
        imported++;
      } else {
        // local wins — no action
        skipped++;
      }

      conflicts.push({
        local_id: local.id,
        remote_id: remote.id,
        reason: resolution.reason,
      });
    }

    // Import relations
    for (const rel of chunk.relations) {
      await this.store.saveRelation(rel).catch(() => { }); // ignore duplicate key
    }

    // Update last sync timestamp
    await this._setLastSyncAt(Date.now());

    return { imported, skipped, conflicts };
  }

  // ── Conflict resolution ───────────────────────────────────────────
  // Default strategy: last-write-wins with revision preference

  async resolveConflict(local: Observation, remote: Observation): Promise<ConflictResolution> {
    // Higher revision_count wins (more evolved)
    if (remote.revision_count > local.revision_count) {
      return {
        winner: "remote",
        reason: `remote has higher revision (${remote.revision_count} vs ${local.revision_count})`,
      };
    }

    if (local.revision_count > remote.revision_count) {
      return {
        winner: "local",
        reason: `local has higher revision (${local.revision_count} vs ${remote.revision_count})`,
      };
    }

    // Same revision — last write wins
    if (remote.updated_at > local.updated_at) {
      return {
        winner: "remote",
        reason: `remote is newer (${new Date(remote.updated_at).toISOString()})`,
      };
    }

    return {
      winner: "local",
      reason: `local is newer or equal (${new Date(local.updated_at).toISOString()})`,
    };
  }

  // ── Vector sync helper ────────────────────────────────────────────

  private async _syncVectors(obs: Observation, chunk: SyncChunk): Promise<void> {
    if (chunk.strategy === "skip") return;

    if (chunk.strategy === "shared-model") {
      const entry = chunk.vectors.find(v => v.obs_id === obs.id);
      if (entry && entry.embedder === this.embedder.modelId() && entry.embeddings.root.length > 0) {
        await this.vectors.insert(obs.id, entry.embeddings);
        return;
      }
    }

    // Default: re-embed from text (always safe)
    const embeddings = await this.embedder.embed(obs);
    await this.vectors.insert(obs.id, embeddings);
  }

  // ── Sync state persistence ────────────────────────────────────────

  private async _getLastSyncAt(): Promise<number> {
    // Reads from sync_manifest table
    const result = await (this.store as any).db?.prepare(
      "SELECT last_sync_at FROM sync_manifest WHERE node_id = ?"
    )?.get(this.nodeId);
    return (result as any)?.last_sync_at ?? 0;
  }

  private async _setLastSyncAt(ts: number): Promise<void> {
    const stats = await this.store.stats();
    const checksum = await this._computeChecksum();
    // Upsert sync manifest
    await (this.store as any).db?.prepare(`
      INSERT OR REPLACE INTO sync_manifest (node_id, last_sync_at, obs_count, checksum)
      VALUES (?, ?, ?, ?)
    `)?.run(this.nodeId, ts, stats.total_observations, checksum);
  }

  private async _computeChecksum(): Promise<string> {
    const all = await this.store.getAll({ limit: 10000 });
    const ids = all.map(o => o.id).sort().join(",");
    if (typeof crypto !== "undefined" && crypto.subtle) {
      const buf = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(ids));
      return Array.from(new Uint8Array(buf)).map(b => b.toString(16).padStart(2, "0")).join("").slice(0, 16);
    }
    return require("crypto").createHash("sha256").update(ids).digest("hex").slice(0, 16);
  }

  // ── IStore delegation — SyncableStore is still an IStore ─────────

  save(obs: Observation) { return this.store.save(obs); }
  update(id: string, patch: Partial<Observation>) { return this.store.update(id, patch); }
  delete(id: string, hard?: boolean) { return this.store.delete(id, hard); }
  getById(id: string) { return this.store.getById(id); }
  getAll(opts?: { project?: string; limit?: number }) { return this.store.getAll(opts); }
  search(query: string, opts: SearchOpts) { return this.store.search(query, opts); }
  saveSession(session: Session) { return this.store.saveSession(session); }
  updateSession(id: string, patch: Partial<Session>) { return this.store.updateSession(id, patch); }
  getSession(id: string) { return this.store.getSession(id); }
  touchSession(id: string, lastActivity: number) { return this.store.touchSession(id, lastActivity); }
  context(project: string, limit?: number) { return this.store.context(project, limit); }
  timeline(sessionId: string) { return this.store.timeline(sessionId); }
  saveRelation(relation: Relation) { return this.store.saveRelation(relation); }
  getRelations(obsId: string) { return this.store.getRelations(obsId); }
  updateRelationStrength(s: string, t: string, strength: number) { return this.store.updateRelationStrength(s, t, strength); }
  findRelation(s: string, t: string, type: string) { return this.store.findRelation(s, t, type); }
  updateRelation(r: Relation) { return this.store.updateRelation(r); }
  deleteRelation(s: string, t: string, type: string) { return this.store.deleteRelation(s, t, type); }
  findRelationsBetween(s: string, t: string) { return this.store.findRelationsBetween(s, t); }
  updateDecay(id: string, s: number, a: number, l: number) { return this.store.updateDecay(id, s, a, l); }
  archive(id: string) { return this.store.archive(id); }
  getWeak(threshold: number) { return this.store.getWeak(threshold); }
  reinforce(id: string) { return this.store.reinforce(id); }
  findByHash(hash: string, project: string, since: number) { return this.store.findByHash(hash, project, since); }
  findByTopicKey(key: string, project: string, scope: string) { return this.store.findByTopicKey(key, project, scope); }
  stats(project?: string) { return this.store.stats(project); }
  logSearch(q: string, p: string, t: ObsType[]) { return this.store.logSearch(q, p, t); }
  getPreferences(project: string, since: number) { return this.store.getPreferences(project, since); }

  // v0.3 — Beliefs (delegate)
  saveBelief(belief: Belief) { return this.store.saveBelief(belief); }
  updateBelief(id: string, patch: Partial<Belief>) { return this.store.updateBelief(id, patch); }
  getBelief(id: string) { return this.store.getBelief(id); }
  listBeliefs(project: string, minConfidence?: number) { return this.store.listBeliefs(project, minConfidence); }
  deleteBelief(id: string) { return this.store.deleteBelief(id); }

  // v0.3 — Consolidation / Episodes (delegate)
  getObsByRoom(room: string, project: string, limit?: number) { return this.store.getObsByRoom(room, project, limit); }
  markSuperseded(obsId: string, beliefId: string) { return this.store.markSuperseded(obsId, beliefId); }
  getByTimeRange(project: string, from: number, to: number) { return this.store.getByTimeRange(project, from, to); }
}

// ─────────────────────────────────────────────
// HTTP sync client — for push/pull against cloud
// ─────────────────────────────────────────────

export class SyncClient {
  constructor(
    private serverUrl: string,
    private token: string,
    private local: ISyncable,
    private strategy: VectorSyncStrategy = "re-embed",
  ) { }

  async push(): Promise<SyncResult> {
    const manifest = await this.local.manifest();
    const chunk = await this.local.exportChunk(manifest.last_sync_at, this.strategy);

    const resp = await fetch(`${this.serverUrl}/sync/push`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Authorization": `Bearer ${this.token}`,
      },
      body: JSON.stringify(chunk),
    });

    if (!resp.ok) throw new Error(`Sync push failed: ${resp.status}`);
    return resp.json() as Promise<SyncResult>;
  }

  async pull(): Promise<SyncResult> {
    const manifest = await this.local.manifest();

    const resp = await fetch(
      `${this.serverUrl}/sync/pull?since=${manifest.last_sync_at}`,
      { headers: { "Authorization": `Bearer ${this.token}` } },
    );

    if (!resp.ok) throw new Error(`Sync pull failed: ${resp.status}`);
    const chunk = await resp.json() as SyncChunk;
    return this.local.importChunk(chunk);
  }

  async bidirectional(): Promise<{ pushed: SyncResult; pulled: SyncResult }> {
    const [pushed, pulled] = await Promise.all([this.push(), this.pull()]);
    return { pushed, pulled };
  }
}

// ─────────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────────

function generateNodeId(): string {
  const suffix = Math.random().toString(36).slice(2, 8);
  return `node_${suffix}`;
}
