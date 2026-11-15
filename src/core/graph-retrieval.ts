import type { IStore, IVectorStore, IEmbedder } from "./interfaces";
import type { Observation, Relation, RelationProvenance, SearchResult } from "./types";
import { buildExcerpt } from "./utils";
import { hybridV4 } from "./hybrid/index";

const DEFAULT_BFS_DEPTH = 2;
const DEFAULT_MIN_STRENGTH = 0.2;
const DEFAULT_CANDIDATE_K = 50;
const DEFAULT_TEMPORAL_WINDOW_MS = 24 * 60 * 60 * 1000; // 24 hours
const DEFAULT_TOP_K = 8;
// Graph-first: use a small number of high-quality anchors for BFS.
// Observations without any graph connection are filtered out by default.
const DEFAULT_ANCHOR_K = 3;
const DEFAULT_ANCHOR_SIM_THRESHOLD = 0.5;

export interface GraphRetrieveOpts {
  depth?: number;
  minStrength?: number;
  candidateK?: number;
  anchorK?: number;
  anchorSimThreshold?: number;
  temporalWindowMs?: number;
  topK?: number;
  project?: string;
  // v0.5 — provenance filtering
  minConfidence?: number;
  allowedProvenance?: RelationProvenance[];
  excludeAmbiguous?: boolean;
}

export interface GraphResult {
  obs: Observation;
  score: number;
  relation_context?: string;
  depth: number;
  sources: ("graph" | "temporal" | "semantic")[];
}

export interface ICrossEncoderReranker {
  rerank(query: string, candidates: Array<{ id: string; text: string }>): Promise<Array<{ id: string; score: number }>>;
}

// ─────────────────────────────────────────────
// GraphRetriever — graph-first retrieval engine
// Flow: embed → cosine top-k anchor → BFS expansion →
//       temporal expansion → rerank → top-K
// ─────────────────────────────────────────────

export class GraphRetriever {
  constructor(
    private store: IStore,
    private vectors: IVectorStore,
    private embedder: IEmbedder,
    private reranker?: ICrossEncoderReranker,
  ) { }

  async retrieve(query: string, opts: GraphRetrieveOpts = {}): Promise<GraphResult[]> {
    const {
      depth = DEFAULT_BFS_DEPTH,
      minStrength = DEFAULT_MIN_STRENGTH,
      candidateK = DEFAULT_CANDIDATE_K,
      anchorK = DEFAULT_ANCHOR_K,
      anchorSimThreshold = DEFAULT_ANCHOR_SIM_THRESHOLD,
      temporalWindowMs = DEFAULT_TEMPORAL_WINDOW_MS,
      topK = DEFAULT_TOP_K,
      project,
      minConfidence,
      allowedProvenance,
      excludeAmbiguous,
    } = opts;

    // 1. Embed query and get cosine top-k anchors
    const queryEmbedding = await this.embedder.embedQuery(query, { level: "drawer" });
    const semanticMatches = await this.vectors.query(queryEmbedding, "drawer", { topK: candidateK });

    // Load anchor observations — only the top anchorK by similarity, above threshold.
    // This is graph-first: pure semantic matches that lack graph context are excluded
    // so isolated observations don't pollute results.
    const sortedMatches = [...semanticMatches].sort((a, b) => b.score - a.score);
    const anchors: Observation[] = [];
    for (const m of sortedMatches.slice(0, anchorK)) {
      if (m.score < anchorSimThreshold) break;
      const obs = await this.store.getById(m.id);
      if (obs && !obs.deleted_at && !obs.archived_at) {
        anchors.push(obs);
      }
    }

    // 2. Graph BFS expansion from anchors
    const graphCandidates = await this.expand(anchors, depth, minStrength, {
      minConfidence,
      allowedProvenance,
      excludeAmbiguous,
    });

    // 3. Temporal expansion from anchors
    const temporalCandidates = await this.temporalExpand(anchors, temporalWindowMs);

    // 4. Merge candidates (anchors + graph + temporal), deduplicate
    const allCandidates = new Map<string, GraphResult>();

    // Anchors start with depth 0
    for (const obs of anchors) {
      allCandidates.set(obs.id, { obs, score: 0, depth: 0, sources: ["semantic"] });
    }

    // Graph candidates — preserve relation context for the top result
    const relationsByObs = new Map<string, Relation>();
    for (const [id, depth, rel] of graphCandidates) {
      if (!allCandidates.has(id)) {
        const obs = await this.store.getById(id);
        if (obs && !obs.deleted_at && !obs.archived_at) {
          allCandidates.set(id, { obs, score: 0, depth, sources: ["graph"] });
          if (rel) relationsByObs.set(id, rel);
        }
      }
    }

    // Attach relation context (provenance + confidence + rationale_for)
    if (relationsByObs.size > 0) {
      for (const [id, rel] of relationsByObs) {
        const candidate = allCandidates.get(id);
        if (candidate) {
          const provenance = rel.provenance ?? "INFERRED";
          const confidence = rel.confidence ?? rel.strength;
          candidate.relation_context =
            `${rel.type} (${provenance}, c=${confidence.toFixed(2)}, s=${rel.strength.toFixed(2)})`;
        }
      }
    }

    // Temporal candidates
    for (const obs of temporalCandidates) {
      if (!allCandidates.has(obs.id)) {
        allCandidates.set(obs.id, { obs, score: 0, depth: 1, sources: ["temporal"] });
      } else {
        // Add temporal source if already present
        allCandidates.get(obs.id)!.sources.push("temporal");
      }
    }

    // 5. Fallback to hybridV4 if graph returns too few results
    if (allCandidates.size < candidateK / 2) {
      const queryEmbedding = await this.embedder.embedQuery(query, { level: "drawer" });
      const hybridResults = await hybridV4({ query, queryEmbedding, project, store: this.store, vectors: this.vectors, limit: candidateK });
      for (const r of hybridResults) {
        if (!allCandidates.has(r.obs.id)) {
          allCandidates.set(r.obs.id, { obs: r.obs, score: r.score, depth: 0, sources: ["semantic"] });
        }
      }
    }

    // 6. Score candidates
    const scored = await this.scoreCandidates(query, [...allCandidates.values()], minStrength);

    // 7. Rerank if available
    let ranked = scored;
    if (this.reranker && process.env.GRAPH_RERANK_ENABLED === "true") {
      ranked = await this.rerank(query, scored, topK);
    } else {
      // Graph score fallback
      ranked = scored
        .sort((a, b) => b.score - a.score)
        .slice(0, topK);
    }

    return ranked;
  }

  async expand(
    anchors: Observation[],
    depth: number,
    minStrength: number,
    opts: {
      minConfidence?: number;
      allowedProvenance?: RelationProvenance[];
      excludeAmbiguous?: boolean;
    } = {},
  ): Promise<Array<[string, number, Relation]>> {
    const { minConfidence, allowedProvenance, excludeAmbiguous } = opts;
    const results: Array<[string, number, Relation]> = [];
    const visited = new Set<string>();

    // Start BFS from each anchor
    const queue: Array<{ id: string; currentDepth: number }> = anchors.map(a => ({ id: a.id, currentDepth: 0 }));
    for (const a of anchors) visited.add(a.id);

    while (queue.length > 0) {
      const { id, currentDepth } = queue.shift()!;
      if (currentDepth >= depth) continue;

      const relations = await this.store.getRelations(id);
      for (const rel of relations) {
        // v0.5 — provenance/confidence filtering
        const provenance = rel.provenance ?? "INFERRED";
        const confidence = rel.confidence ?? rel.strength;
        if (provenance === "AMBIGUOUS" && (excludeAmbiguous ?? true)) continue;
        if (allowedProvenance && !allowedProvenance.includes(provenance)) continue;
        if (minConfidence !== undefined && confidence < minConfidence) continue;
        // v0.5 — effective edge weight: strength * confidence
        if (rel.strength * confidence < minStrength) continue;
        const nextId = rel.source_id === id ? rel.target_id : rel.source_id;
        if (visited.has(nextId)) continue;
        visited.add(nextId);

        results.push([nextId, currentDepth + 1, rel]);
        queue.push({ id: nextId, currentDepth: currentDepth + 1 });
      }
    }

    return results;
  }

  async temporalExpand(anchors: Observation[], windowMs: number): Promise<Observation[]> {
    const results: Observation[] = [];
    for (const anchor of anchors) {
      const from = anchor.created_at - windowMs;
      const to = anchor.created_at + windowMs;
      const obs = await this.store.getByTimeRange(anchor.project, from, to);
      for (const o of obs) {
        if (o.id !== anchor.id) {
          results.push(o);
        }
      }
    }
    return results;
  }

  private async scoreCandidates(query: string, candidates: GraphResult[], minStrength: number): Promise<GraphResult[]> {
    const queryEmbedding = await this.embedder.embedQuery(query, { level: "drawer" });

    for (const candidate of candidates) {
      // Semantic similarity
      const obsEmbedding = await this.embedder.embed(candidate.obs);
      const semanticScore = cosineSim(queryEmbedding, obsEmbedding.drawer);

      // v0.5 — graph_score = max(strength * confidence) * depthPenalty
      // We recompute the edge strength/confidence for the strongest edge used to reach this candidate.
      const depthPenalty = candidate.depth === 0 ? 1.0 : 1 / (1 + candidate.depth);
      let bestEdgeWeight = 1.0;
      if (candidate.depth > 0) {
        // Look up strongest incoming edge
        const incoming = await this.store.getRelations(candidate.obs.id);
        let maxW = 0;
        for (const r of incoming) {
          const w = r.strength * (r.confidence ?? r.strength);
          if (w > maxW) maxW = w;
        }
        bestEdgeWeight = maxW;
      }
      const graphScore = bestEdgeWeight * depthPenalty;

      // Temporal score based on recency
      const ageMs = Date.now() - candidate.obs.created_at;
      const temporalScore = Math.exp(-ageMs / (30 * 24 * 60 * 60 * 1000)); // decay over 30 days

      // v0.5 — project_centrality signal
      const centralityScore = candidate.obs.project_centrality ?? 0;

      candidate.score = semanticScore * 0.4 + graphScore * 0.25 + temporalScore * 0.2 + centralityScore * 0.15;
    }

    return candidates;
  }

  private async rerank(query: string, candidates: GraphResult[], topK: number): Promise<GraphResult[]> {
    if (!this.reranker || candidates.length === 0) return candidates;

    const reranked = await this.reranker.rerank(
      query,
      candidates.map(c => ({ id: c.obs.id, text: buildExcerpt(c.obs.content, 300) }))
    );

    const scoreMap = new Map(reranked.map(r => [r.id, r.score]));

    for (const c of candidates) {
      c.score = scoreMap.get(c.obs.id) ?? c.score;
    }

    return candidates
      .sort((a, b) => b.score - a.score)
      .slice(0, topK);
  }
}

function cosineSim(a: number[], b: number[]): number {
  let dot = 0, normA = 0, normB = 0;
  for (let i = 0; i < a.length; i++) {
    dot += a[i] * b[i];
    normA += a[i] * a[i];
    normB += b[i] * b[i];
  }
  return dot / (Math.sqrt(normA) * Math.sqrt(normB) + 1e-8);
}
