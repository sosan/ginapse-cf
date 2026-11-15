import type { IStore, IVectorStore } from "./interfaces";
import type {
  Observation, Episode, Belief,
} from "./types";

const DEFAULT_TEMPORAL_WINDOW_MS = 6 * 60 * 60 * 1000; // ±6 hours
const MAX_EPISODE_SIZE = 15;
const CACHE_TTL_MS = 5 * 60 * 1000; // 5 minutes

interface EpisodeCache {
  episode: Episode;
  at: number;
}

// ─────────────────────────────────────────────
// EpisodeReconstructor — builds coherent episodes from search anchors
// ─────────────────────────────────────────────

export class EpisodeReconstructor {
  constructor(
    private store: IStore,
    private vectors: IVectorStore,
  ) {
    this._cache = new Map();
  }

  private _cache: Map<string, EpisodeCache>;

  async reconstruct(
    anchor: Observation,
    opts: EpisodeOpts = {},
  ): Promise<Episode> {
    const {
      temporalWindowMs = DEFAULT_TEMPORAL_WINDOW_MS,
      graphDepth = 2,
      maxSize = MAX_EPISODE_SIZE,
      includeBeliefs = true,
    } = opts;

    // Check cache
    const cached = this._cache.get(anchor.id);
    if (cached && Date.now() - cached.at < CACHE_TTL_MS) {
      return cached.episode;
    }

    // 1. Temporal expansion
    const temporal = await this._temporalExpand(anchor, temporalWindowMs);

    // 2. Graph expansion (BFS depth N)
    const related = await this._graphExpand([anchor.id], graphDepth, 0.2);

    // 3. Topic siblings (same room)
    const topic_siblings = await this._topicSiblings(anchor, 5);

    // 4. Belief overlay
    const beliefs = includeBeliefs
      ? await this.store.listBeliefs(anchor.project, 0.5)
      : [];

    // 5. Merge and cap at maxSize
    const allObs = this._mergeAndRank(
      anchor, temporal, related, topic_siblings, maxSize,
    );

    // 6. Compute coherence score
    const coherence = this._coherenceScore(allObs);

    const episode: Episode = {
      anchor,
      temporal: temporal.filter(o => o.id !== anchor.id),
      related: related.filter(o => o.id !== anchor.id),
      topic_siblings: topic_siblings.filter(o => o.id !== anchor.id && !allObs.some(a => a.id === o.id)),
      beliefs: beliefs.filter(b => b.evidence_ids.some(eid => allObs.some(o => o.id === eid))),
      coherence,
    };

    // Cache
    this._cache.set(anchor.id, { episode, at: Date.now() });

    return episode;
  }

  private async _temporalExpand(
    anchor: Observation,
    windowMs: number,
  ): Promise<Observation[]> {
    const from = anchor.created_at - windowMs;
    const to = anchor.created_at + windowMs;
    return this.store.getByTimeRange(anchor.project, from, to);
  }

  private async _graphExpand(
    anchorIds: string[],
    maxDepth: number,
    minStrength: number,
  ): Promise<Observation[]> {
    const visited = new Set<string>(anchorIds);
    const queue: { id: string; currentDepth: number }[] = anchorIds.map(id => ({ id, currentDepth: 0 }));
    const result: Observation[] = [];

    while (queue.length > 0) {
      const { id, currentDepth } = queue.shift()!;
      if (currentDepth >= maxDepth) continue;

      const relations = await this.store.getRelations(id);
      for (const rel of relations) {
        if (rel.strength < minStrength) continue;
        const nextId = rel.source_id === id ? rel.target_id : rel.source_id;
        if (visited.has(nextId)) continue;
        visited.add(nextId);

        const obs = await this.store.getById(nextId);
        if (!obs || obs.deleted_at) continue;

        result.push(obs);
        queue.push({ id: nextId, currentDepth: currentDepth + 1 });
      }
    }

    return result;
  }

  private async _topicSiblings(
    anchor: Observation,
    limit: number,
  ): Promise<Observation[]> {
    if (!anchor.room) return [];
    const obs = await this.store.getObsByRoom(anchor.room, anchor.project, limit + 1);
    return obs.filter(o => o.id !== anchor.id).slice(0, limit);
  }

  private _mergeAndRank(
    anchor: Observation,
    temporal: Observation[],
    related: Observation[],
    topic_siblings: Observation[],
    maxSize: number,
  ): Observation[] {
    const seen = new Set<string>([anchor.id]);
    const result: Observation[] = [anchor];

    // Priority: temporal > related > topic_siblings
    const groups = [
      temporal.filter(o => !seen.has(o.id) && result.length < maxSize),
      related.filter(o => !seen.has(o.id) && result.length < maxSize),
      topic_siblings.filter(o => !seen.has(o.id) && result.length < maxSize),
    ];

    for (const group of groups) {
      for (const o of group) {
        if (result.length >= maxSize) break;
        if (seen.has(o.id)) continue;
        seen.add(o.id);
        result.push(o);
      }
      if (result.length >= maxSize) break;
    }

    // Rank by saliency + project_centrality + recency within limit
    return result
      .sort((a, b) => {
        const scoreA = (a.saliency ?? 0.5) * 0.6
          + (a.project_centrality ?? 0) * 0.3
          + (a.strength ?? 0) * 0.1;
        const scoreB = (b.saliency ?? 0.5) * 0.6
          + (b.project_centrality ?? 0) * 0.3
          + (b.strength ?? 0) * 0.1;
        return scoreB - scoreA;
      })
      .slice(0, maxSize);
  }

  private _coherenceScore(observations: Observation[]): number {
    if (observations.length < 2) return 1.0;

    // Temporal compactness: low std dev of timestamps = higher coherence
    const timestamps = observations.map(o => o.created_at);
    const mean = timestamps.reduce((s, t) => s + t, 0) / timestamps.length;
    const variance = timestamps.reduce((s, t) => s + (t - mean) ** 2, 0) / timestamps.length;
    const stdDev = Math.sqrt(variance);
    const temporalScore = 1 / (1 + stdDev / (24 * 60 * 60 * 1000)); // normalize to ~1 day

    // Relation density: observations with relations = higher coherence
    let relationCount = 0;
    for (const o of observations) {
      const rels = observations.filter(other => other.id !== o.id);
      relationCount += rels.length * 0.1; // approximate
    }
    const densityScore = Math.min(1, relationCount / observations.length);

    // Avg saliency
    const saliencyScore = observations.reduce((s, o) => s + (o.saliency ?? 0.5), 0) / observations.length;

    return (temporalScore * 0.4 + densityScore * 0.3 + saliencyScore * 0.3);
  }
}

export interface EpisodeOpts {
  temporalWindowMs?: number;
  graphDepth?: number;
  maxSize?: number;
  includeBeliefs?: boolean;
}
