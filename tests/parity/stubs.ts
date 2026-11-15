// ─────────────────────────────────────────────
// Deterministic stubs for the parity fixtures.
//
// These replace Ollama/LanceDB/AsyncScheduler with pure, replicable
// stand-ins so the TypeScript side and the future Go side produce
// bit-comparable outputs. The algorithms below are CONTRACT:
// they must be ported to Go EXACTLY (see README.md "Contract").
// ─────────────────────────────────────────────

import type {
  IEmbedder, IVectorStore, IScheduler, EmbedQueryOpts, VectorQueryOpts,
} from "../../src/core/interfaces";
import type { Observation, EmbeddingMap, VectorMatch } from "../../src/core/types";
import { cosineSim } from "../../src/core/utils";
import { createHash } from "crypto";

export const STUB_EMBEDDER_ID = "deterministic-stub@v1";
export const STUB_DIMS = 64;

// ── Deterministic vector from text ──────────
//
// Contract (must match Go implementation byte-for-byte in float64):
//   1. k = first 4 bytes of sha256(text), as big-endian uint32.
//   2. for i in 0..63:
//        d = sha256("<k>:<i>")
//        a = first 4 bytes of d as big-endian uint32
//        b = next 4 bytes of  d as big-endian uint32
//        v[i] = (a / 4294967296) * 2 - 1
//   3. No normalization — raw values in (-1, 1).
//
export function stubVec(text: string): number[] {
  const hash = createHash("sha256").update(text, "utf8").digest();
  // eslint-disable-next-line no-bitwise
  const k = (hash[0] as number) * 0x1000000 + (hash[1] as number) * 0x10000 + (hash[2] as number) * 0x100 + (hash[3] as number);
  const vec = new Array<number>(STUB_DIMS);
  for (let i = 0; i < STUB_DIMS; i++) {
    const d = createHash("sha256").update(`${k}:${i}`, "ascii").digest();
    const a = (d[0] as number) * 0x1000000 + (d[1] as number) * 0x10000 + (d[2] as number) * 0x100 + (d[3] as number);
    vec[i] = (a / 4294967296) * 2 - 1;
  }
  return vec;
}

// ── Text builders — copied 1:1 from src/adapters/local/OllamaEmbedder.ts ──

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

export class DeterministicEmbedder implements IEmbedder {
  async embed(obs: Observation): Promise<EmbeddingMap> {
    return {
      root:   stubVec(buildRootText(obs)),
      wing:   stubVec(buildWingText(obs)),
      room:   stubVec(buildRoomText(obs)),
      drawer: stubVec(buildDrawerText(obs)),
    };
  }

  async embedQuery(text: string, _opts?: EmbedQueryOpts): Promise<number[]> {
    return stubVec(text);
  }

  modelId(): string {
    return STUB_EMBEDDER_ID;
  }

  dimensions(): number {
    return STUB_DIMS;
  }
}

export class StubVectorStore implements IVectorStore {
  // insertion-ordered (JS Map + Go slice) — deterministic trivia-order is by id
  private store = new Map<string, EmbeddingMap>();

  async insert(id: string, embeddings: EmbeddingMap): Promise<void> {
    this.store.set(id, embeddings);
  }

  async query(embedding: number[], level: string, opts: VectorQueryOpts): Promise<VectorMatch[]> {
    if (!(level === "root" || level === "wing" || level === "room" || level === "drawer")) {
      throw new Error(`StubVectorStore: unknown level ${String(level)}`);
    }
    const out: VectorMatch[] = [];
    for (const [id, embs] of this.store) {
      const v = embs[level as keyof EmbeddingMap];
      if (!v || v.length === 0) continue;
      const score = cosineSim(embedding, v);
      if (opts.threshold != null && score < opts.threshold) continue;
      out.push({ id, score });
    }
    // deterministic tie-break: score desc, then id ascending
    out.sort((a, b) => (b.score - a.score) || (a.id < b.id ? -1 : 1));
    return out.slice(0, opts.topK);
  }

  async delete(ids: string[]): Promise<void> {
    for (const id of ids) this.store.delete(id);
  }

  async embedderVersion(): Promise<string> {
    return STUB_EMBEDDER_ID;
  }
}

// Same semantics as src/adapters/local/AsyncScheduler.ts (fire-and-forget,
// errors logged to stderr). Request-level determinism is achieved by the
// driver waiting a quiet gap after each write call (see run-parity.ts).
export class StableScheduler implements IScheduler {
  schedule(fn: () => Promise<void>): void {
    fn().catch((err: unknown) => console.error("[ginapse/scheduler]", err));
  }
}
