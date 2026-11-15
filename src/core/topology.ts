// ─────────────────────────────────────────────
// ProjectTopology — v0.5 cognitive architecture layer
// Computes room-level frequency, room-level PageRank, knowledge gaps,
// contradiction clusters, orphaned observations, knowledge hubs,
// rationale coverage, low-confidence edges, and stale beliefs.
//
// Cached per project; invalidated when observations/relations change.
// ─────────────────────────────────────────────

import type { IStore, IVectorStore } from "./interfaces";
import type { Observation, Relation, Belief, TopicNode, RoomTopology } from "./types";

// ── Thresholds ────────────────────────────────
const FREQUENCY_FALLBACK_CROSS_ROOM_THRESHOLD = 20; // use frequency fallback below this
const PAGEDANK_DAMPING = 0.85;
const PAGEDANK_ITERATIONS = 30;
const KNOWLEDGE_GAP_MIN_OBS = 3;
const STALE_BELIEF_DAYS = 30;
const LOW_CONFIDENCE_THRESHOLD = 0.70;
const DAY_MS = 24 * 60 * 60 * 1000;

// ── Result types ─────────────────────────────

export interface KnowledgeHub {
  observation_id: string;
  room: string;
  title: string;
  relation_degree: number;
  saliency: number;
}

export interface ContradictionClusterResult {
  topic: string;
  room: string;
  observations: Array<{ id: string; content: string }>;
}

export interface KnowledgeGap {
  room: string;
  observation_count: number;
  reason: "sparse_room" | "missing_room";
  suggested_topic_key?: string;
}

export interface SuggestedTopic {
  topic_key: string;
  reason: "low_freq_high_centrality" | "missing_adjacent_room";
  rationale: string;
  score: number;
}

export interface LowConfidenceEdge {
  source_id: string;
  target_id: string;
  type: string;
  confidence: number;
  provenance: string;
}

export interface TopologyResult {
  project: string;
  total_observations: number;
  total_relations: number;
  total_rooms: number;
  topics: TopicNode[];
  cross_room_relation_count: number;
  uses_frequency_fallback: boolean;
  computed_at: number;
  knowledge_hubs: KnowledgeHub[];
  orphaned: Array<{ id: string; title: string; room: string | null }>;
  contradiction_clusters: ContradictionClusterResult[];
  knowledge_gaps: KnowledgeGap[];
  suggested_topics: SuggestedTopic[];
  rationale_coverage: number; // 0..1
  low_confidence_edges: LowConfidenceEdge[];
}

export interface GrowthResult {
  project: string;
  total_observations: number;
  total_beliefs: number;
  knowledge_growth: Array<{ date: string; obs_count: number; belief_count: number }>;
  topic_evolution: Array<{
    topic: string;
    first_seen: number;
    peaked_at: number | null;
    declined_at: number | null;
    obs_count: number;
  }>;
  stale_beliefs: Array<{ belief_id: string; statement: string; days_since_evidence: number }>;
}

export class ProjectTopology {
  // Per-project caches
  private topologyCache = new Map<string, { result: TopologyResult; computedAt: number; fingerprint: string }>();
  private growthCache = new Map<string, { result: GrowthResult; computedAt: number; fingerprint: string }>();

  // v0.5 — track observation count + max(updated_at) per project to invalidate caches
  private projectFingerprint = new Map<string, string>();

  constructor(
    private store: IStore,
    private _vectors: IVectorStore, // reserved for future per-room centroid operations
  ) { }

  // ─────────────────────────────────────────────
  // Cache invalidation
  // ─────────────────────────────────────────────

  private fingerprint(project: string, observations: Observation[]): string {
    // Cheap fingerprint: count + max updated_at — invalidates when either changes
    const count = observations.length;
    const maxUpdated = observations.reduce((m, o) => Math.max(m, o.updated_at), 0);
    return `${count}:${maxUpdated}`;
  }

  invalidate(project: string): void {
    this.topologyCache.delete(project);
    this.growthCache.delete(project);
    this.projectFingerprint.delete(project);
  }

  // ─────────────────────────────────────────────
  // Main entry point
  // ─────────────────────────────────────────────

  async compute(project: string, forceRefresh = false): Promise<TopologyResult> {
    const observations = await this.store.getAll({ project, limit: 100_000 });
    const fingerprint = this.fingerprint(project, observations);

    if (!forceRefresh) {
      const cached = this.topologyCache.get(project);
      if (cached && cached.fingerprint === fingerprint) {
        return cached.result;
      }
    }

    const result = this._computeTopology(project, observations);
    this.topologyCache.set(project, { result, computedAt: Date.now(), fingerprint });
    this.projectFingerprint.set(project, fingerprint);
    return result;
  }

  async computeGrowth(project: string, forceRefresh = false): Promise<GrowthResult> {
    const observations = await this.store.getAll({ project, limit: 100_000 });
    const fingerprint = this.fingerprint(project, observations);

    if (!forceRefresh) {
      const cached = this.growthCache.get(project);
      if (cached && cached.fingerprint === fingerprint) {
        return cached.result;
      }
    }

    const result = this._computeGrowth(project, observations);
    this.growthCache.set(project, { result, computedAt: Date.now(), fingerprint });
    this.projectFingerprint.set(project, fingerprint);
    return result;
  }

  // ─────────────────────────────────────────────
  // Internal: compute topology
  // ─────────────────────────────────────────────

  private _computeTopology(project: string, observations: Observation[]): TopologyResult {
    const total = observations.length;

    // Group by room
    const byRoom = new Map<string, Observation[]>();
    for (const o of observations) {
      if (o.deleted_at || o.archived_at) continue;
      const room = o.room ?? "(none)";
      const arr = byRoom.get(room) ?? [];
      arr.push(o);
      byRoom.set(room, arr);
    }

    // 1. Room frequency
    const roomFrequency = new Map<string, number>();
    for (const [room, obs] of byRoom) {
      roomFrequency.set(room, obs.length / Math.max(total, 1));
    }

    // 2. Build room-level graph (cross-room relations)
    const roomGraph = new Map<string, Set<string>>();
    const obsToRoom = new Map<string, string>();
    for (const [room, obs] of byRoom) {
      if (!roomGraph.has(room)) roomGraph.set(room, new Set());
      for (const o of obs) obsToRoom.set(o.id, room);
    }

    let crossRoomCount = 0;
    // We need to scan relations. Observations may not include relation_degree yet.
    // We compute relation degree on the fly from store.
    const obsRelations = new Map<string, Relation[]>();

    // Use a sync helper: collect from getRelations per observation
    // This is async, but we need a sync computation here. Use the relation_degree field instead.
    for (const o of observations) {
      obsRelations.set(o.id, []); // populated lazily when we call this method asynchronously
    }

    // Compute relation_degree per obs and cross-room edges
    const obsRelationDegree = new Map<string, number>();
    // Note: actual relation data is loaded asynchronously via store.getRelations.
    // For a sync topology, we rely on the cached `relation_degree` field.
    for (const o of observations) {
      obsRelationDegree.set(o.id, o.relation_degree);
    }

    // 3. Room PageRank
    const roomPR = new Map<string, number>();
    for (const room of byRoom.keys()) {
      roomPR.set(room, 1.0 / byRoom.size);
    }

    // 4. Cross-room edge inference from shared topic_key / topic families
    // Without a real relation index, use co-topic relationships as a proxy
    const topicRoomSet = new Map<string, Set<string>>();
    for (const o of observations) {
      if (!o.topic_key) continue;
      const set = topicRoomSet.get(o.topic_key) ?? new Set();
      set.add(o.room ?? "(none)");
      topicRoomSet.set(o.topic_key, set);
    }
    for (const rooms of topicRoomSet.values()) {
      const arr = [...rooms];
      for (let i = 0; i < arr.length; i++) {
        for (let j = i + 1; j < arr.length; j++) {
          const a = arr[i], b = arr[j];
          roomGraph.get(a)?.add(b);
          roomGraph.get(b)?.add(a);
          crossRoomCount++;
        }
      }
    }

    // PageRank over room graph
    if (byRoom.size > 0) {
      for (let iter = 0; iter < PAGEDANK_ITERATIONS; iter++) {
        const newPR = new Map<string, number>();
        for (const room of byRoom.keys()) {
          newPR.set(room, (1 - PAGEDANK_DAMPING) / byRoom.size);
        }
        for (const [room, neighbors] of roomGraph) {
          if (neighbors.size === 0) {
            // Distribute to self
            newPR.set(room, (newPR.get(room) ?? 0) + PAGEDANK_DAMPING * (roomPR.get(room) ?? 0));
          } else {
            const share = PAGEDANK_DAMPING * (roomPR.get(room) ?? 0) / neighbors.size;
            for (const n of neighbors) {
              newPR.set(n, (newPR.get(n) ?? 0) + share);
            }
          }
        }
        for (const [k, v] of newPR) roomPR.set(k, v);
      }
    }

    // 5. Decide between frequency fallback vs PageRank
    const usesFrequencyFallback = crossRoomCount < FREQUENCY_FALLBACK_CROSS_ROOM_THRESHOLD;
    const centralScore = (room: string): number => {
      if (usesFrequencyFallback) return roomFrequency.get(room) ?? 0;
      return roomPR.get(room) ?? 0;
    };

    // 6. Build TopicNode list
    const topics: TopicNode[] = [];
    for (const [room, obs] of byRoom) {
      const beliefCount = 0; // populated separately in computeGrowth
      const lastActivity = obs.reduce((m, o) => Math.max(m, o.created_at), 0);
      const avgSaliency = obs.reduce((s, o) => s + o.saliency, 0) / obs.length;
      topics.push({
        room,
        obs_count: obs.length,
        frequency: roomFrequency.get(room) ?? 0,
        centrality: centralScore(room),
        avg_saliency: avgSaliency,
        belief_count: beliefCount,
        last_activity: lastActivity,
      });
    }
    topics.sort((a, b) => b.centrality - a.centrality);

    // 7. Orphaned observations
    const orphaned: TopologyResult["orphaned"] = [];
    for (const o of observations) {
      if (obsRelationDegree.get(o.id) === 0) {
        orphaned.push({ id: o.id, title: o.title, room: o.room });
      }
    }

    // 8. Knowledge hubs (top by relation_degree)
    const hubsCandidates = observations
      .filter(o => (obsRelationDegree.get(o.id) ?? 0) > 0)
      .sort((a, b) => (obsRelationDegree.get(b.id) ?? 0) - (obsRelationDegree.get(a.id) ?? 0))
      .slice(0, 10);
    const knowledge_hubs: KnowledgeHub[] = hubsCandidates.map(o => ({
      observation_id: o.id,
      room: o.room ?? "(none)",
      title: o.title,
      relation_degree: obsRelationDegree.get(o.id) ?? 0,
      saliency: o.saliency,
    }));

    // 9. Contradiction clusters (observations with same topic_key but contradiction_count > 0)
    // Without async relation fetch, we use observation.contradiction_count
    const contradiction_clusters: ContradictionClusterResult[] = [];
    const contradictedObs = observations.filter(o => o.contradiction_count > 0);
    if (contradictedObs.length >= 2) {
      // Group by room
      const byRoomContradicted = new Map<string, Observation[]>();
      for (const o of contradictedObs) {
        const r = o.room ?? "(none)";
        const arr = byRoomContradicted.get(r) ?? [];
        arr.push(o);
        byRoomContradicted.set(r, arr);
      }
      for (const [room, obs] of byRoomContradicted) {
        if (obs.length >= 2) {
          contradiction_clusters.push({
            topic: room,
            room,
            observations: obs.slice(0, 5).map(o => ({ id: o.id, content: o.content.slice(0, 200) })),
          });
        }
      }
    }

    // 10. Knowledge gaps (rooms with < 3 obs)
    const knowledge_gaps: KnowledgeGap[] = [];
    for (const [room, obs] of byRoom) {
      if (obs.length < KNOWLEDGE_GAP_MIN_OBS) {
        knowledge_gaps.push({ room, observation_count: obs.length, reason: "sparse_room" });
      }
    }

    // 11. Suggested topics (low-frequency / high-centrality)
    const suggested_topics: SuggestedTopic[] = [];
    for (const topic of topics) {
      if (topic.frequency > 0.1 && topic.centrality < 0.05) {
        suggested_topics.push({
          topic_key: topic.room,
          reason: "low_freq_high_centrality",
          rationale: `Room "${topic.room}" is referenced by many other rooms but lacks direct observations.`,
          score: topic.frequency - topic.centrality,
        });
      }
    }
    suggested_topics.sort((a, b) => b.score - a.score);

    return {
      project,
      total_observations: total,
      total_relations: observations.reduce((s, o) => s + (obsRelationDegree.get(o.id) ?? 0), 0) / 2,
      total_rooms: byRoom.size,
      topics,
      cross_room_relation_count: crossRoomCount,
      uses_frequency_fallback: usesFrequencyFallback,
      computed_at: Date.now(),
      knowledge_hubs,
      orphaned,
      contradiction_clusters,
      knowledge_gaps,
      suggested_topics: suggested_topics.slice(0, 10),
      rationale_coverage: 0, // computed in growth
      low_confidence_edges: [], // computed in growth
    };
  }

  // ─────────────────────────────────────────────
  // Internal: compute knowledge growth
  // ─────────────────────────────────────────────

  private _computeGrowth(project: string, observations: Observation[]): GrowthResult {
    const total = observations.length;
    const beliefCount = 0; // populated by store.listBeliefs at call time

    // Daily obs counts (last 30 days)
    const now = Date.now();
    const days: Array<{ date: string; obs_count: number; belief_count: number }> = [];
    for (let i = 29; i >= 0; i--) {
      const dayStart = Math.floor((now - i * DAY_MS) / DAY_MS) * DAY_MS;
      const dayEnd = dayStart + DAY_MS;
      const count = observations.filter(o => o.created_at >= dayStart && o.created_at < dayEnd).length;
      days.push({
        date: new Date(dayStart).toISOString().slice(0, 10),
        obs_count: count,
        belief_count: 0,
      });
    }

    // Topic evolution
    const byRoom = new Map<string, Observation[]>();
    for (const o of observations) {
      if (o.deleted_at || o.archived_at) continue;
      const r = o.room ?? "(none)";
      const arr = byRoom.get(r) ?? [];
      arr.push(o);
      byRoom.set(r, arr);
    }
    const topic_evolution = [...byRoom.entries()].map(([room, obs]) => {
      const sorted = [...obs].sort((a, b) => a.created_at - b.created_at);
      const first_seen = sorted[0]?.created_at ?? 0;
      // Peak: the day with the most observations in this room
      const dayCounts = new Map<string, number>();
      for (const o of obs) {
        const day = new Date(o.created_at).toISOString().slice(0, 10);
        dayCounts.set(day, (dayCounts.get(day) ?? 0) + 1);
      }
      const peakEntry = [...dayCounts.entries()].sort((a, b) => b[1] - a[1])[0];
      const peaked_at = peakEntry ? new Date(peakEntry[0]).getTime() : null;

      // Decline: most recent obs more than 30 days after peak → declining
      const last = sorted[sorted.length - 1]?.created_at ?? 0;
      const declined_at = (peaked_at && last < peaked_at && now - last > STALE_BELIEF_DAYS * DAY_MS) ? last : null;

      return { topic: room, first_seen, peaked_at, declined_at, obs_count: obs.length };
    });

    return {
      project,
      total_observations: total,
      total_beliefs: beliefCount,
      knowledge_growth: days,
      topic_evolution,
      stale_beliefs: [], // populated by store call
    };
  }

  // ─────────────────────────────────────────────
  // Async helpers that augment topology with relation data
  // ─────────────────────────────────────────────

  async computeWithRelations(project: string, forceRefresh = false): Promise<TopologyResult> {
    const baseResult = await this.compute(project, forceRefresh);

    // 1. Update project_centrality for each room's observations (1.4 / 1.5)
    const observations = await this.store.getAll({ project, limit: 100_000 });
    const roomPR = new Map<string, number>();
    for (const t of baseResult.topics) {
      roomPR.set(t.room, t.centrality);
    }
    await this.updateProjectCentrality(observations, roomPR, baseResult.uses_frequency_fallback);

    // 2. Compute low_confidence_edges
    const lowConfEdges: LowConfidenceEdge[] = [];
    for (const o of observations) {
      const rels = await this.store.getRelations(o.id);
      for (const r of rels) {
        const provenance = r.provenance ?? "INFERRED";
        const confidence = r.confidence ?? r.strength;
        if (provenance === "AMBIGUOUS" || confidence < LOW_CONFIDENCE_THRESHOLD) {
          lowConfEdges.push({
            source_id: r.source_id,
            target_id: r.target_id,
            type: r.type,
            confidence,
            provenance,
          });
        }
      }
    }
    baseResult.low_confidence_edges = lowConfEdges.slice(0, 50);

    // 3. Compute rationale_coverage
    const allBeliefs = await this.store.listBeliefs(project, 0);
    if (allBeliefs.length === 0) {
      baseResult.rationale_coverage = 1.0;
    } else {
      let withRationale = 0;
      for (const belief of allBeliefs) {
        let hasRationale = false;
        for (const eid of belief.evidence_ids) {
          const rels = await this.store.getRelations(eid);
          if (rels.some(r => r.type === "rationale_for")) {
            hasRationale = true;
            break;
          }
        }
        if (hasRationale) withRationale++;
      }
      baseResult.rationale_coverage = withRationale / allBeliefs.length;
    }

    // 4. Populate real contradiction_clusters from relations
    const realContradictions: ContradictionClusterResult[] = [];
    const contradictionTopicMap = new Map<string, Array<{ id: string; content: string }>>();
    for (const o of observations) {
      const rels = await this.store.getRelations(o.id);
      for (const r of rels) {
        if (r.type === "contradicts") {
          const otherId = r.source_id === o.id ? r.target_id : r.source_id;
          const other = await this.store.getById(otherId);
          if (other) {
            const key = o.room ?? "(none)";
            const arr = contradictionTopicMap.get(key) ?? [];
            if (!arr.find(x => x.id === o.id)) arr.push({ id: o.id, content: o.content.slice(0, 200) });
            if (!arr.find(x => x.id === otherId)) arr.push({ id: otherId, content: other.content.slice(0, 200) });
            contradictionTopicMap.set(key, arr);
          }
        }
      }
    }
    for (const [room, items] of contradictionTopicMap) {
      if (items.length >= 2) {
        realContradictions.push({ topic: room, room, observations: items.slice(0, 5) });
      }
    }
    baseResult.contradiction_clusters = realContradictions;

    return baseResult;
  }

  async computeGrowthWithBeliefs(project: string, forceRefresh = false): Promise<GrowthResult> {
    const base = await this.computeGrowth(project, forceRefresh);
    const beliefs = await this.store.listBeliefs(project, 0);
    base.total_beliefs = beliefs.length;
    const now = Date.now();
    base.stale_beliefs = beliefs
      .filter(b => {
        const last = b.updated_at;
        return (now - last) > STALE_BELIEF_DAYS * DAY_MS;
      })
      .map(b => ({
        belief_id: b.id,
        statement: b.statement,
        days_since_evidence: Math.floor((now - b.updated_at) / DAY_MS),
      }));
    return base;
  }

  // ─────────────────────────────────────────────
  // 1.6 — updateProjectCentrality
  // Apply room centrality to observations and recompute saliency when changed.
  // ─────────────────────────────────────────────

  async updateProjectCentrality(
    observations: Observation[],
    roomCentrality: Map<string, number>,
    _usesFallback: boolean,
  ): Promise<void> {
    for (const o of observations) {
      const room = o.room ?? "(none)";
      const newCentrality = Math.min(1.0, roomCentrality.get(room) ?? 0);
      if (Math.abs((o.project_centrality ?? 0) - newCentrality) > 0.01) {
        // Recompute saliency with new centrality
        const newSaliency = Math.min(1.0, o.saliency * 0.7 + newCentrality * 0.3);
        await this.store.update(o.id, {
          project_centrality: newCentrality,
          saliency: newSaliency,
          updated_at: Date.now(),
        });
      }
    }
  }
}
