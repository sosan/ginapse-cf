import type { IVectorStore, IStore } from "./interfaces";
import type { Observation, MemSaveInput, DedupeResult } from "./types";
import { SEMANTIC_DEDUP_THRESHOLDS } from "./types";

export class SemanticDeduplicator {
  constructor(private store: IStore, private vectors: IVectorStore) { }

  async check(input: MemSaveInput, queryEmbedding: number[]): Promise<DedupeResult> {
    if (input.skip_dedup) return { action: "create" };
    const threshold = SEMANTIC_DEDUP_THRESHOLDS[input.type] ?? 0.85;
    const candidates = await this.vectors.query(queryEmbedding, "drawer", { topK: 5, threshold: threshold - 0.05 });
    if (candidates.length === 0) return { action: "create" };
    for (const c of candidates) {
      if (c.score < threshold) continue;
      const existing = await this.store.getById(c.id);
      if (!existing || existing.project !== input.project || existing.type !== input.type || existing.deleted_at) continue;
      return { action: "reinforce", existing_id: existing.id, similarity: c.score, threshold };
    }
    return { action: "create" };
  }

  async reinforce(existingId: string, input: MemSaveInput, _similarity: number): Promise<void> {
    const existing = await this.store.getById(existingId);
    if (!existing) return;
    const now = Date.now();
    const mergedFrom: string[] = existing.merged_from ? JSON.parse(existing.merged_from) : [];
    if (!mergedFrom.includes(input.session_id)) mergedFrom.push(input.session_id);
    const richer = (a: string, b: string) => {
      const score = (t: string) => t.length + (["what:", "why:", "where:", "learned:"].reduce((s, m) => s + (t.toLowerCase().includes(m) ? 100 : 0), 0));
      return score(b) > score(a) * 1.2 ? b : a;
    };
    await this.store.update(existingId, {
      content: richer(existing.content, input.content),
      verbatim: (existing.verbatim && input.verbatim)
        ? (input.verbatim.length > existing.verbatim.length ? input.verbatim : existing.verbatim)
        : (input.verbatim ?? existing.verbatim),
      evidence_count: existing.evidence_count + 1,
      merged_from: JSON.stringify(mergedFrom),
      access_count: existing.access_count + 1,
      last_accessed: now, strength: Math.min(1.0, existing.strength + 0.05),
      last_seen_at: now, updated_at: now,
    });
  }
}
