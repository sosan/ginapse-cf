import type { IStore, IVectorStore } from "../interfaces";
import type { SearchResult, Observation } from "../types";
import { buildExcerpt } from "../utils";

// ─────────────────────────────────────────────
// Hybrid v4 retrieval — MemPalace inspired
// 5 signals fused with Reciprocal Rank Fusion
// ─────────────────────────────────────────────
//
// Signal 1: FTS5 keyword search (Ginapse original)
// Signal 2: Semantic search on drawer embedding (json2vec)
// Signal 3: Temporal proximity boost (MemPalace)
// Signal 4: Preference patterns (MemPalace)
// Signal 5: Decay weight (Ebbinghaus — our addition)

export interface HybridV4Input {
  query: string;
  queryEmbedding: number[];
  project?: string;
  store: IStore;
  vectors: IVectorStore;
  limit: number;
}

interface ScoredResult {
  obs: Observation;
  score: number;
  sources: SearchResult["sources"];
}

// RRF constant — standard value, higher = less aggressive rank fusion
const K = 60;

export async function hybridV4(input: HybridV4Input): Promise<ScoredResult[]> {
  const { query, queryEmbedding, project, store, vectors, limit } = input;

  // ── Run all 5 signals in parallel ────────────────────────────────
  const [ftsResults, semanticMatches, preferences] = await Promise.all([
    // Signal 1: FTS5 keyword
    store.search(query, { project, limit: 20, includeArchived: false }),

    // Signal 2: Semantic — drawer level (content-focused)
    vectors.query(queryEmbedding, "drawer", { topK: 20, returnMetadata: true }),

    // Signal 4: Preference patterns (last 30 days)
    project
      ? store.getPreferences(project, Date.now() - 30 * 86_400_000)
      : Promise.resolve([]),
  ]);

  // ── Signal 3: Temporal proximity ─────────────────────────────────
  // Anchor on the top semantic result, boost temporally nearby obs
  const temporalScores = new Map<string, number>();
  if (semanticMatches.length > 0) {
    const anchorId = semanticMatches[0].id;
    const anchor = await store.getById(anchorId);
    if (anchor) {
      const nearby = await store.search("*", {
        project,
        limit: 30,
        since: anchor.created_at - 7 * 86_400_000, // ±7 days around anchor
      });
      for (const r of nearby) {
        const daysDiff = Math.abs(r.obs.created_at - anchor.created_at) / 86_400_000;
        temporalScores.set(r.obs.id, 1 / (1 + daysDiff));
      }
    }
  }

  // ── Build preference boost map ────────────────────────────────────
  const preferenceBoost = new Map<string, number>();
  const maxAccess = Math.max(...preferences.map(p => p.access_count), 1);
  for (const pref of preferences) {
    // Normalize to 0-1 range
    preferenceBoost.set(`${pref.obs_type}/${pref.topic_family}`, pref.access_count / maxAccess);
  }

  // ── Collect all candidate IDs ─────────────────────────────────────
  const allIds = new Set<string>([
    ...ftsResults.map(r => r.obs.id),
    ...semanticMatches.map(m => m.id),
    ...[...temporalScores.keys()],
  ]);

  // ── Load all candidates (may already have most from ftsResults) ───
  const obsMap = new Map<string, Observation>();
  for (const r of ftsResults) obsMap.set(r.obs.id, r.obs);

  // Load missing candidates
  const missing = [...allIds].filter(id => !obsMap.has(id));
  await Promise.all(
    missing.map(async id => {
      const obs = await store.getById(id);
      if (obs && !obs.deleted_at && !obs.archived_at) obsMap.set(id, obs);
    })
  );

  // ── Build rank maps (1-indexed) ────────────────────────────────────
  const ftsRank = new Map<string, number>();
  ftsResults.forEach((r, i) => ftsRank.set(r.obs.id, i + 1));

  const semanticRank = new Map<string, number>();
  semanticMatches.forEach((m, i) => semanticRank.set(m.id, i + 1));

  const temporalRank = new Map<string, number>();
  const sortedTemporal = [...temporalScores.entries()].sort(([, a], [, b]) => b - a);
  sortedTemporal.forEach(([id], i) => temporalRank.set(id, i + 1));

  // ── RRF fusion with decay weight ──────────────────────────────────
  const scored: ScoredResult[] = [];

  for (const id of allIds) {
    const obs = obsMap.get(id);
    if (!obs) continue;

    // RRF scores per signal
    const ftsSc = ftsRank.has(id) ? 1 / (K + ftsRank.get(id)!) : 0;
    const semanticSc = semanticRank.has(id) ? 1 / (K + semanticRank.get(id)!) : 0;
    const temporalSc = temporalRank.has(id) ? 1 / (K + temporalRank.get(id)!) : 0;

    // Preference boost (additive, small weight)
    const prefKey = `${obs.type}/${obs.room ?? ""}`;
    const prefBoost = (preferenceBoost.get(prefKey) ?? 0) * 0.05;

    // Signal 5: Decay weight — penalizes weak memories slightly
    // Does not dominate, only breaks ties
    const decayBoost = obs.strength * 0.1;

    // v0.5 — Signal 6: project_centrality boost (topology-aware ranking)
    const centralityBoost = (obs.project_centrality ?? 0) * 0.10;

    const score =
      ftsSc * 0.30 +  // keyword match weight
      semanticSc * 0.35 +  // semantic match weight
      temporalSc * 0.20 +  // temporal proximity weight
      prefBoost +         // preference pattern additive
      decayBoost +        // decay additive
      centralityBoost;    // v0.5 topology centrality additive

    const sources: SearchResult["sources"] = [];
    if (ftsSc > 0) sources.push("fts5");
    if (semanticSc > 0) sources.push("semantic");
    if (temporalSc > 0) sources.push("temporal");
    if (prefBoost > 0) sources.push("preference");
    if (centralityBoost > 0) sources.push("centrality");

    scored.push({ obs, score, sources });
  }

  return scored
    .sort((a, b) => b.score - a.score)
    .slice(0, limit);
}

// ─────────────────────────────────────────────
// Eval strategy wrappers — for IEvaluator
// ─────────────────────────────────────────────

export function makeFTS5Strategy(store: IStore) {
  return async (query: string, project: string) => {
    const results = await store.search(query, { project, limit: 10 });
    return results;
  };
}

export function makeSemanticStrategy(vectors: IVectorStore, embedder: { embedQuery: (q: string) => Promise<number[]> }) {
  return async (query: string, _project: string) => {
    const emb = await embedder.embedQuery(query);
    const matches = await vectors.query(emb, "drawer", { topK: 10 });
    // Return as SearchResult shape — scores only, no obs hydration here
    return matches.map(m => ({
      obs: { id: m.id } as any,
      score: m.score,
      excerpt: "",
      sources: ["semantic" as const],
    }));
  };
}

export function makeHybridV4Strategy(
  store: IStore,
  vectors: IVectorStore,
  embedder: { embedQuery: (q: string) => Promise<number[]> },
) {
  return async (query: string, project: string) => {
    const queryEmbedding = await embedder.embedQuery(query);
    const results = await hybridV4({ query, queryEmbedding, project, store, vectors, limit: 10 });
    // Map ScoredResult → SearchResult (add excerpt for evaluator compatibility)
    return results.map(r => ({
      obs: r.obs,
      score: r.score,
      excerpt: buildExcerpt(r.obs.content, 150),
      sources: r.sources,
    }));
  };
}
