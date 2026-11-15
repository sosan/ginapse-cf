import type { IEmbedder, EmbedQueryOpts } from "../../core/interfaces";
import type { Observation, EmbeddingMap } from "../../core/types";

// ─────────────────────────────────────────────
// OllamaEmbedder — local embedder
// Phase 1: nomic-embed-text (768 dims, CPU-friendly)
// Phase 2: routes to json2vec LitServe if configured
// ─────────────────────────────────────────────

interface OllamaEmbedderConfig {
  model: string;
  phase: 1 | 2 | 3;
  baseUrl?: string;      // default: http://localhost:11434
  jsonVecUrl?: string;      // Phase 2/3: json2vec LitServe
}

const DEFAULT_BASE = "http://localhost:11434";
const DIMS = 768;

export class OllamaEmbedder implements IEmbedder {
  private baseUrl: string;

  constructor(private config: OllamaEmbedderConfig) {
    this.baseUrl = config.baseUrl ?? DEFAULT_BASE;
  }

  async embed(obs: Observation): Promise<EmbeddingMap> {
    if (this.config.phase >= 2 && this.config.jsonVecUrl) {
      return this._jsonVecEmbed(obs);
    }
    return this._ollamaEmbed(obs);
  }

  async embedQuery(text: string, opts?: EmbedQueryOpts): Promise<number[]> {
    if (this.config.phase >= 2 && this.config.jsonVecUrl && opts?.pruned) {
      const resp = await fetch(`${this.config.jsonVecUrl}/embed-query`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text, pruned: opts.pruned, level: opts.level ?? "drawer" }),
      });
      const { embedding } = await resp.json() as { embedding: number[] };
      return embedding;
    }

    const embedding = await this._callOllama(text);
    return embedding;
  }

  modelId(): string {
    if (this.config.phase >= 2 && this.config.jsonVecUrl) {
      return `json2vec-local@${this.config.jsonVecUrl}`;
    }
    return `ollama/${this.config.model}`;
  }

  dimensions(): number {
    return DIMS;
  }

  // ── Ollama: 4 calls for 4 palace levels ────────────────────────
  // Slightly expensive but correct phase-1 behavior.
  // json2vec does this in one structured forward pass.

  private async _ollamaEmbed(obs: Observation): Promise<EmbeddingMap> {
    const [root, wing, room, drawer] = await Promise.all([
      this._callOllama(buildRootText(obs)),
      this._callOllama(buildWingText(obs)),
      this._callOllama(buildRoomText(obs)),
      this._callOllama(buildDrawerText(obs)),
    ]);
    return { root, wing, room, drawer };
  }

  private async _callOllama(text: string): Promise<number[]> {
    const resp = await fetch(`${this.baseUrl}/api/embeddings`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ model: this.config.model, prompt: text }),
    });

    if (!resp.ok) {
      throw new Error(`Ollama embedding failed: ${resp.status} ${await resp.text()}`);
    }

    const data = await resp.json() as { embedding: number[] };
    return data.embedding;
  }

  // ── json2vec: one structured call, 4 attributed outputs ────────

  private async _jsonVecEmbed(obs: Observation): Promise<EmbeddingMap> {
    const resp = await fetch(`${this.config.jsonVecUrl}/embed`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        wing: obs.project,
        scope: obs.scope,
        type: obs.type,
        agent: obs.agent,
        room: obs.room,
        title: obs.title,
        content: obs.content,
        verbatim: obs.verbatim,
        topic_key: obs.topic_key,
        created_at: obs.created_at,
        revision_count: obs.revision_count,
        access_count: obs.access_count,
        output: ["root", "root/wing", "root/room", "root/drawer"],
      }),
    });

    if (!resp.ok) {
      console.error(`[json2vec] embed failed (${resp.status}) — falling back to Ollama`);
      return this._ollamaEmbed(obs);
    }

    const data = await resp.json() as {
      "root": number[];
      "root/wing": number[];
      "root/room": number[];
      "root/drawer": number[];
    };

    return {
      root: data["root"],
      wing: data["root/wing"],
      room: data["root/room"],
      drawer: data["root/drawer"],
    };
  }
}

// Text builders — mirror WorkersAIEmbedder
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
