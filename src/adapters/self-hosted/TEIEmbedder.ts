import type { IEmbedder, EmbedQueryOpts } from "../../core/interfaces";
import type { Observation, EmbeddingMap } from "../../core/types";

// ─────────────────────────────────────────────
// TEIEmbedder — HuggingFace Text Embeddings Inference
//
// Replaces OllamaEmbedder with a production-grade server:
//   - Automatic request batching (multiple agents = 1 GPU/CPU pass)
//   - ONNX int8 quantization (~130MB vs ~500MB Ollama)
//   - Multilingual models out of the box
//   - Prometheus metrics at /metrics
//   - OpenAI-compatible /embeddings endpoint
//
// Docker:
//   docker run -p 8080:80 \
//     ghcr.io/huggingface/text-embeddings-inference:cpu-1.5 \
//     --model-id BAAI/bge-base-en-v1.5 --max-batch-tokens 16384
//
// Multilingual (recommended for non-English content):
//   docker run -p 8080:80 \
//     ghcr.io/huggingface/text-embeddings-inference:cpu-1.5 \
//     --model-id intfloat/multilingual-e5-large --max-batch-tokens 8192
// ─────────────────────────────────────────────

export interface TEIConfig {
  baseUrl: string;   // e.g. http://localhost:8080
  model?: string;   // informational only — TEI serves one model per instance
  dims?: number;   // dimensions of the model output (default: 768)
  timeout?: number;   // request timeout in ms (default: 30000)
}

// Models that work well with TEI for ginapse-cf use cases
export const TEI_MODELS = {
  // English, fast, small RAM
  BGE_SMALL: "BAAI/bge-small-en-v1.5",    // 384 dims, ~60MB
  // English, best quality/size tradeoff (recommended default)
  BGE_BASE: "BAAI/bge-base-en-v1.5",     // 768 dims, ~130MB
  // English, highest quality
  BGE_LARGE: "BAAI/bge-large-en-v1.5",    // 1024 dims, ~330MB
  // Multilingual — 100 languages, same quality as BGE_BASE
  E5_MULTILINGUAL: "intfloat/multilingual-e5-large",  // 1024 dims, ~560MB
  // Multilingual, smaller
  E5_SMALL_MULTI: "intfloat/multilingual-e5-small",   // 384 dims, ~120MB
  // Nomic — long context (8192 tokens), English
  NOMIC: "nomic-ai/nomic-embed-text-v1.5",   // 768 dims, ~130MB
} as const;

export class TEIEmbedder implements IEmbedder {
  private readonly baseUrl: string;
  private readonly _modelId: string;
  private readonly _dims: number;
  private readonly timeout: number;

  constructor(config: TEIConfig) {
    this.baseUrl = config.baseUrl.replace(/\/$/, "");
    this._modelId = config.model ?? TEI_MODELS.BGE_BASE;
    this._dims = config.dims ?? 768;
    this.timeout = config.timeout ?? 30_000;
  }

  // ── embed() — 4 palace-level texts in one batch call ─────────────
  // TEI batches them internally into a single forward pass.
  // ~4× faster than 4 sequential Ollama calls.

  async embed(obs: Observation): Promise<EmbeddingMap> {
    const texts = [
      buildRootText(obs),
      buildWingText(obs),
      buildRoomText(obs),
      buildDrawerText(obs),
    ];

    const vectors = await this._batchEmbed(texts);

    return {
      root: vectors[0],
      wing: vectors[1],
      room: vectors[2],
      drawer: vectors[3],
    };
  }

  // ── embedQuery() — single vector for search queries ───────────────

  async embedQuery(text: string, opts?: EmbedQueryOpts): Promise<number[]> {
    // TEI accepts OpenAI-compatible format
    const vectors = await this._batchEmbed([text]);
    return vectors[0];
  }

  modelId(): string { return `tei/${this._modelId}`; }
  dimensions(): number { return this._dims; }

  // ── Health check — verify TEI is reachable ────────────────────────

  async healthCheck(): Promise<{ ok: boolean; model: string; version: string }> {
    try {
      const resp = await fetch(`${this.baseUrl}/info`, {
        signal: AbortSignal.timeout(5_000),
      });
      if (!resp.ok) return { ok: false, model: "", version: "" };
      const info = await resp.json() as { model_id: string; version: string };
      return { ok: true, model: info.model_id, version: info.version };
    } catch {
      return { ok: false, model: "", version: "" };
    }
  }

  // ── Metrics — exposes Prometheus counters ─────────────────────────

  async metrics(): Promise<string> {
    const resp = await fetch(`${this.baseUrl}/metrics`);
    return resp.text();
  }

  // ─────────────────────────────────────────────
  // TEI HTTP API
  // POST /embed — takes array of strings, returns array of vectors
  // ─────────────────────────────────────────────

  private async _batchEmbed(texts: string[]): Promise<number[][]> {
    const resp = await fetch(`${this.baseUrl}/embed`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ inputs: texts, normalize: true }),
      signal: AbortSignal.timeout(this.timeout),
    });

    if (!resp.ok) {
      const body = await resp.text().catch(() => "");
      throw new Error(`TEI embed failed: ${resp.status} — ${body.slice(0, 200)}`);
    }

    // TEI returns: number[][] (one vector per input)
    return resp.json() as Promise<number[][]>;
  }
}

// ─────────────────────────────────────────────
// Palace-level text builders
// Mirrors WorkersAIEmbedder and OllamaEmbedder
// ─────────────────────────────────────────────

function buildRootText(obs: Observation): string {
  return [obs.title, obs.type, obs.project, obs.topic_key, obs.content, obs.verbatim ?? ""]
    .filter(Boolean).join(" | ");
}

function buildWingText(obs: Observation): string {
  return [`project:${obs.project}`, `type:${obs.type}`, `scope:${obs.scope}`]
    .filter(Boolean).join(" ");
}

function buildRoomText(obs: Observation): string {
  return [obs.room ? `room:${obs.room}` : "", obs.topic_key ?? "", obs.type, obs.title]
    .filter(Boolean).join(" ");
}

function buildDrawerText(obs: Observation): string {
  return [obs.content, obs.verbatim ?? ""].filter(Boolean).join("\n\n");
}
