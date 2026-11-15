import type { IStore, IVectorStore, IEmbedder } from "./interfaces";
import type {
  Observation, Belief, ConsolidationResult, ContradictionCluster, Relation,
} from "./types";
import { cosineSim } from "./ginapse";

const SIMILARITY_THRESHOLD = 0.75;
const MIN_GROUP_SIZE = 3;
const MIN_CONTRADICTION_CLUSTER_SIZE = 2;

// v0.5 — Auto-form thresholds for AutomaticBeliefFormation
export const AUTO_FORM_MIN_OBS = 5;
export const AUTO_FORM_MIN_SALIENCY = 0.6;
export const AUTO_FORM_MIN_AGE_DAYS = 7;

// v0.5 — Belief reinforcement / decay tuning
export const BELIEF_REINFORCEMENT_DELTA = 0.05;
export const BELIEF_DECAY_DELTA = 0.10;
export const RATIONALE_DECAY_BONUS = 0.10;
export const BELIEF_MIN_CONFIDENCE = 0.10;

// v0.5 — Stale belief threshold
export const STALE_BELIEF_DAYS = 30;

// ─────────────────────────────────────────────
// ConsolidationPipeline
// Runs after session end — groups observations by room,
// forms beliefs from similar clusters, updates project centrality.
// ─────────────────────────────────────────────

export class ConsolidationPipeline {
  constructor(
    private store: IStore,
    private vectors: IVectorStore,
    private embedder: IEmbedder,
  ) { }

  async consolidate(project: string, since: number): Promise<ConsolidationResult> {
    const start = Date.now();
    let beliefs_formed = 0;
    let beliefs_updated = 0;
    let obs_processed = 0;
    let obs_superseded = 0;
    const contradictionClusters: ContradictionCluster[] = [];

    // Group observations by room for the project
    const roomGroups = await this._groupByRoom(project, since);
    obs_processed = Array.from(roomGroups.values()).reduce((sum, obs) => sum + obs.length, 0);

    // v0.4: identify contradiction clusters before forming beliefs.
    // A cluster is 2+ observations in the same room connected by "contradicts" relations.
    for (const [room, observations] of roomGroups) {
      const cluster = await this._findContradictionCluster(room, observations);
      if (cluster) contradictionClusters.push(cluster);
    }

    for (const [room, observations] of roomGroups) {
      if (observations.length < MIN_GROUP_SIZE) continue;

      // Check if belief already exists for this room
      const existingBeliefs = await this.store.listBeliefs(project, 0);
      const existingForRoom = existingBeliefs.filter(b =>
        b.statement.includes(room) || b.evidence_ids.some(id =>
          observations.some(o => o.id === id)
        )
      );

      // Try to form a belief from this group
      const belief = await this.formBelief(observations, project, room);
      if (belief) {
        const existing = existingForRoom[0];
        if (existing) {
          // Update existing belief's evidence
          await this.store.updateBelief(existing.id, {
            evidence_ids: [...new Set([...existing.evidence_ids, ...belief.evidence_ids])],
            updated_at: Date.now(),
          });
          beliefs_updated++;
        } else {
          await this.store.saveBelief(belief);
          beliefs_formed++;
          // Mark observations as superseded_by this belief
          for (const obsId of belief.evidence_ids) {
            await this.store.markSuperseded(obsId, belief.id);
            obs_superseded++;
          }
          // Update project_centrality of the room
          await this._updateRoomCentrality(room, project, observations.length);
        }
      }
    }

    return {
      beliefs_formed,
      beliefs_updated,
      obs_processed,
      obs_superseded,
      duration_ms: Date.now() - start,
      contradiction_clusters: contradictionClusters,
    };
  }

  // v0.5 — findBeliefs / auto-form beliefs proactively
  async findBeliefs(project: string): Promise<Belief[]> {
    return this._autoFormBeliefs(project);
  }

  private async _autoFormBeliefs(project: string): Promise<Belief[]> {
    const result: Belief[] = [];
    const observations = await this.store.getAll({ project, limit: 100_000 });
    const now = Date.now();
    const minAge = now - AUTO_FORM_MIN_AGE_DAYS * 24 * 60 * 60 * 1000;

    // Group by room
    const byRoom = new Map<string, Observation[]>();
    for (const o of observations) {
      if (o.deleted_at || o.archived_at) continue;
      const r = o.room ?? "(none)";
      const arr = byRoom.get(r) ?? [];
      arr.push(o);
      byRoom.set(r, arr);
    }

    for (const [room, obs] of byRoom) {
      if (obs.length < AUTO_FORM_MIN_OBS) continue;
      const oldest = obs.reduce((m, o) => Math.min(m, o.created_at), now);
      if (oldest > minAge) continue;
      const avgSal = obs.reduce((s, o) => s + o.saliency, 0) / obs.length;
      if (avgSal < AUTO_FORM_MIN_SALIENCY) continue;
      const allContradictions = obs.reduce((s, o) => s + o.contradiction_count, 0);
      if (allContradictions > obs.length) continue;

      const belief = await this.formBelief(obs, project, room);
      if (belief) {
        await this.store.saveBelief(belief);
        result.push(belief);
      }
    }
    return result;
  }

  async formBelief(
    observations: Observation[],
    project: string,
    room: string,
  ): Promise<Belief | null> {
    if (observations.length < MIN_GROUP_SIZE) return null;

    // v0.5 — Filter AMBIGUOUS evidence (ignore), weight by provenance/confidence
    // We collect evidence observations and their associated incoming relation provenance
    // to compute a confidence score that reflects how strongly the evidence ties together.
    const evidenceWeights: number[] = [];

    for (const obs of observations) {
      const incomingRels = await this.store.getRelations(obs.id);
      // Average confidence of non-AMBIGUOUS relations, or 1.0 if no relations
      const goodRels = incomingRels.filter(r => (r.provenance ?? "INFERRED") !== "AMBIGUOUS");
      if (goodRels.length > 0) {
        evidenceWeights.push(
          goodRels.reduce((s, r) => s + (r.confidence ?? r.strength), 0) / goodRels.length,
        );
      } else {
        evidenceWeights.push(1.0);
      }
    }

    // Compute pairwise cosine similarity — skip if avg < threshold
    let totalSim = 0;
    let pairCount = 0;
    const embeddings: Map<string, number[]> = new Map();

    // Embed all observations
    for (const obs of observations) {
      try {
        const embs = await this.embedder.embed(obs);
        embeddings.set(obs.id, embs.drawer);
      } catch {
        // Skip if embedding fails
      }
    }

    // Compute average pairwise similarity
    const ids = observations.map(o => o.id).filter((id): id is string => embeddings.has(id));
    for (let i = 0; i < ids.length; i++) {
      for (let j = i + 1; j < ids.length; j++) {
        const embA = embeddings.get(ids[i])!;
        const embB = embeddings.get(ids[j])!;
        if (embA && embB) {
          totalSim += cosineSim(embA, embB);
          pairCount++;
        }
      }
    }

    if (pairCount === 0) return null;
    const avgSim = totalSim / pairCount;
    if (avgSim < SIMILARITY_THRESHOLD) return null;

    // Form belief — confidence reflects saliency AND provenance weighting
    const avgSaliency = observations.reduce((s, o) => s + o.saliency, 0) / observations.length;
    const avgEvidenceWeight = evidenceWeights.reduce((s, w) => s + w, 0) / evidenceWeights.length;
    const centralObs = observations.sort((a, b) => b.saliency - a.saliency)[0];
    const now = Date.now();

    return {
      id: crypto.randomUUID(),
      project,
      statement: (centralObs?.content ?? room).slice(0, 200),
      confidence: Math.min(1, avgSaliency * avgEvidenceWeight),
      evidence_ids: observations.map(o => o.id),
      contradicted_by: [],
      pinned: false,
      created_at: now,
      updated_at: now,
      deleted_at: null,
    };
  }

  async updateBeliefConfidence(beliefId: string, contradictionId: string): Promise<void> {
    const belief = await this.store.getBelief(beliefId);
    if (!belief) return;

    const newConfidence = Math.max(0.1, belief.confidence - 0.1);
    await this.store.updateBelief(beliefId, {
      confidence: newConfidence,
      contradicted_by: [...belief.contradicted_by, contradictionId],
      updated_at: Date.now(),
    });
  }

  private async _findContradictionCluster(
    room: string,
    observations: Observation[],
  ): Promise<ContradictionCluster | null> {
    const ids = new Set(observations.map(o => o.id));
    const clusterIds = new Set<string>();
    let relationCount = 0;

    for (const obs of observations) {
      const relations = await this.store.getRelations(obs.id);
      for (const rel of relations) {
        if (rel.type !== "contradicts") continue;
        const otherId = rel.source_id === obs.id ? rel.target_id : rel.source_id;
        if (!ids.has(otherId)) continue;
        clusterIds.add(obs.id);
        clusterIds.add(otherId);
        relationCount++;
      }
    }

    if (clusterIds.size < MIN_CONTRADICTION_CLUSTER_SIZE) return null;
    return { topic: room, observations: [...clusterIds], relation_count: relationCount };
  }

  private async _groupByRoom(
    project: string,
    since: number,
  ): Promise<Map<string, Observation[]>> {
    const all = await this.store.getAll({ project, limit: 10000 });
    const groups = new Map<string, Observation[]>();

    for (const obs of all) {
      if (obs.deleted_at) continue;
      if (obs.created_at < since) continue;
      if (!obs.room) continue;
      const existing = groups.get(obs.room) ?? [];
      existing.push(obs);
      groups.set(obs.room, existing);
    }

    return groups;
  }

  private async _updateRoomCentrality(
    room: string,
    project: string,
    obsCount: number,
  ): Promise<void> {
    // Bump project_centrality for all observations in this room
    const obs = await this.store.getObsByRoom(room, project);
    for (const o of obs) {
      await this.store.update(o.id, {
        project_centrality: Math.min(1, (o.project_centrality ?? 0) + 0.05),
        updated_at: Date.now(),
      });
    }
  }
}
