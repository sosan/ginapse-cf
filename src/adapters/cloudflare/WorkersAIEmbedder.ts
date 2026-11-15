import type { IEmbedder, EmbedQueryOpts } from "../../core/interfaces";
import type { Observation, EmbeddingMap } from "../../core/types";

// ─────────────────────────────────────────────
// WorkersAIEmbedder
// Default: @cf/baai/bge-base-en-v1.5 (768 dims)
// Optional: routes to external json2vec LitServe
// ─────────────────────────────────────────────

const MODEL = "@cf/baai/bge-base-en-v1.5";
const DIMS = 768;

export class WorkersAIEmbedder implements IEmbedder {
  constructor(
    private ai: Ai,
    private jsonVecUrl?: string,
  ) { }

  async embed(obs: Observation): Promise<EmbeddingMap> {
    // Route to json2vec when available (Phase 2/3)
    if (this.jsonVecUrl) {
      return this._jsonVecEmbed(obs);
    }
    // Phase 1: flat text embeddings — one vector reused across all levels
    // json2vec replaces this with proper attributed embeddings
    return this._flatEmbed(obs);
  }

  async embedQuery(text: string, opts?: EmbedQueryOpts): Promise<number[]> {
    if (this.jsonVecUrl && opts?.pruned) {
      // json2vec zero-shot ablation: embed query without specific fields
      const resp = await fetch(`${this.jsonVecUrl}/embed-query`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text, pruned: opts.pruned, level: opts.level ?? "drawer" }),
      });
      const { embedding } = await resp.json() as { embedding: number[] };
      return embedding;
    }

    const result = await this.ai.run(MODEL, { text: [text] }) as { data: number[][] };
    return result.data[0] ?? [];
  }

  modelId(): string {
    return this.jsonVecUrl ? `json2vec@${this.jsonVecUrl}` : MODEL;
  }

  dimensions(): number {
    return DIMS;
  }

  // ── Phase 1: flat text embedding ─────────────────────────────────
  // One Workers AI call. Same vector for all palace levels.
  // Good enough for cold start; json2vec replaces when available.

  private async _flatEmbed(obs: Observation): Promise<EmbeddingMap> {
    // Build palace-aware text prompts per level
    const texts = [
      buildRootText(obs),    // root: everything
      buildWingText(obs),    // wing: identity (project, agent, type)
      buildRoomText(obs),    // room: topic family
      buildDrawerText(obs),  // drawer: content + verbatim
    ];

    const result = await this.ai.run(MODEL, { text: texts }) as { data: number[][] };

    return {
      root: result.data[0] ?? [],
      wing: result.data[1] ?? [],
      room: result.data[2] ?? [],
      drawer: result.data[3] ?? [],
    };
  }

  // ── Phase 2/3: json2vec attributed embeddings ─────────────────────
  // Sends structured observation to LitServe endpoint.
  // Returns proper palace-level embeddings with rotary attention.

  private async _jsonVecEmbed(obs: Observation): Promise<EmbeddingMap> {
    const resp = await fetch(`${this.jsonVecUrl}/embed`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        // Map Observation to json2vec schema fields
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
        // Output addresses: root, root/wing, root/room, root/drawer
        output: ["root", "root/wing", "root/room", "root/drawer"],
      }),
    });

    if (!resp.ok) {
      console.error(`[json2vec] embed failed: ${resp.status} — falling back to flat`);
      return this._flatEmbed(obs);
    }

    const data = await resp.json() as JsonVecResponse;

    return {
      root: data["root"] ?? [],
      wing: data["root/wing"] ?? [],
      room: data["root/room"] ?? [],
      drawer: data["root/drawer"] ?? [],
    };
  }
}

// ─────────────────────────────────────────────
// Text builders — palace-level aware prompts
// ─────────────────────────────────────────────

function buildRootText(obs: Observation): string {
  return [
    obs.title,
    obs.type,
    obs.project,
    obs.topic_key,
    obs.content,
    obs.verbatim ?? "",
  ].filter(Boolean).join(" | ");
}

function buildWingText(obs: Observation): string {
  return [
    `project:${obs.project}`,
    `type:${obs.type}`,
    obs.agent ? `agent:${obs.agent}` : "",
    `scope:${obs.scope}`,
  ].filter(Boolean).join(" ");
}

function buildRoomText(obs: Observation): string {
  return [
    obs.room ? `room:${obs.room}` : "",
    obs.topic_key ?? "",
    obs.type,
    obs.title,
  ].filter(Boolean).join(" ");
}

function buildDrawerText(obs: Observation): string {
  return [obs.content, obs.verbatim ?? ""].filter(Boolean).join("\n\n");
}

interface JsonVecResponse {
  "root": number[];
  "root/wing": number[];
  "root/room": number[];
  "root/drawer": number[];
}
