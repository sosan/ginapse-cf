import { logger } from "../utils/logger";

export interface ICrossEncoderReranker {
  rerank(query: string, candidates: Array<{ id: string; text: string }>): Promise<Array<{ id: string; score: number }>>;
}

// ─────────────────────────────────────────────
// TEIReranker — calls a TEI-compatible rerank endpoint
// ─────────────────────────────────────────────

export class TEIReranker implements ICrossEncoderReranker {
  constructor(private endpoint: string) { }

  async rerank(query: string, candidates: Array<{ id: string; text: string }>): Promise<Array<{ id: string; score: number }>> {
    try {
      const resp = await fetch(this.endpoint, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          query,
          texts: candidates.map(c => c.text),
        }),
      });
      if (!resp.ok) throw new Error(`TEI rerank failed: ${resp.status}`);
      const data = (await resp.json()) as { scores: number[] };
      return candidates.map((c, i) => ({ id: c.id, score: data.scores[i] ?? 0 }));
    } catch (err) {
      logger.error("TEIReranker failed, falling back to graph score", err);
      return candidates.map(c => ({ id: c.id, score: 0 }));
    }
  }
}

// ─────────────────────────────────────────────
// OpenAIReranker — calls OpenAI rerank API
// ─────────────────────────────────────────────

export class OpenAIReranker implements ICrossEncoderReranker {
  constructor(private apiKey: string, private model = "text-rerank-002") { }

  async rerank(query: string, candidates: Array<{ id: string; text: string }>): Promise<Array<{ id: string; score: number }>> {
    try {
      const resp = await fetch("https://api.openai.com/v1/rerank", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${this.apiKey}`,
        },
        body: JSON.stringify({
          model: this.model,
          query,
          documents: candidates.map(c => c.text),
        }),
      });
      if (!resp.ok) throw new Error(`OpenAI rerank failed: ${resp.status}`);
      const data = (await resp.json()) as { results: Array<{ index: number; relevance_score: number }> };
      const out = new Array<{ id: string; score: number }>(candidates.length).fill({ id: "", score: 0 });
      for (const r of data.results) {
        out[r.index] = { id: candidates[r.index].id, score: r.relevance_score };
      }
      return out;
    } catch (err) {
      logger.error("OpenAIReranker failed, falling back to graph score", err);
      return candidates.map(c => ({ id: c.id, score: 0 }));
    }
  }
}

// ─────────────────────────────────────────────
// GraphScoreReranker — no external model, uses graph score
// ─────────────────────────────────────────────

export class GraphScoreReranker implements ICrossEncoderReranker {
  async rerank(_query: string, candidates: Array<{ id: string; text: string }>): Promise<Array<{ id: string; score: number }>> {
    return candidates.map(c => ({ id: c.id, score: 0 }));
  }
}
