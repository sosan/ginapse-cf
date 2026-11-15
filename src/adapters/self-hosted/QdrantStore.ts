import type { IVectorStore, VectorQueryOpts } from "../../core/interfaces";
import type { EmbeddingMap, VectorMatch } from "../../core/types";

// ─────────────────────────────────────────────
// QdrantStore — self-hosted vector store
// Uses Qdrant HTTP API (no client library needed)
//
// Setup:
//   docker run -p 6333:6333 qdrant/qdrant
//
// Creates 4 collections (one per palace level):
//   ginapse_root, ginapse_wing, ginapse_room, ginapse_drawer
// ─────────────────────────────────────────────

type Level = "root" | "wing" | "room" | "drawer";
const LEVELS: Level[] = ["root", "wing", "room", "drawer"];
const COLLECTION = (level: Level) => `ginapse_${level}`;

export class QdrantStore implements IVectorStore {
  private initialized = false;

  constructor(
    private baseUrl: string = "http://localhost:6333",
    private dims: number = 768,
  ) { }

  // Lazy-init: create collections if they don't exist
  private async _init(): Promise<void> {
    if (this.initialized) return;

    for (const level of LEVELS) {
      const name = COLLECTION(level);
      const exists = await this._collectionExists(name);
      if (!exists) {
        await this._createCollection(name);
      }
    }

    this.initialized = true;
  }

  // ── Insert ────────────────────────────────────

  async insert(id: string, embeddings: EmbeddingMap): Promise<void> {
    await this._init();

    await Promise.all(
      LEVELS.map(level =>
        this._upsertPoint(COLLECTION(level), {
          id: hashId(id),     // Qdrant needs numeric or UUID point IDs
          vector: embeddings[level],
          payload: { obs_id: id, level },
        })
      )
    );
  }

  // ── Query ─────────────────────────────────────

  async query(
    embedding: number[],
    level: Level,
    opts: VectorQueryOpts,
  ): Promise<VectorMatch[]> {
    await this._init();

    const body: Record<string, unknown> = {
      vector: embedding,
      limit: opts.topK,
      with_payload: true,
      with_vector: false,
    };

    if (opts.threshold !== undefined) {
      body.score_threshold = opts.threshold;
    }

    if (opts.filter) {
      body.filter = {
        must: Object.entries(opts.filter).map(([key, value]) => ({
          key: `payload.${key}`,
          match: { value },
        })),
      };
    }

    const resp = await this._fetch(
      `collections/${COLLECTION(level)}/points/search`,
      "POST",
      body,
    );

    const data = await resp.json() as {
      result: Array<{ id: number; score: number; payload: Record<string, unknown> }>;
    };

    return data.result.map(r => ({
      id: r.payload.obs_id as string,
      score: r.score,
      ...(opts.returnMetadata ? { metadata: r.payload } : {}),
    }));
  }

  // ── Delete ────────────────────────────────────

  async delete(ids: string[]): Promise<void> {
    await this._init();

    const pointIds = ids.map(hashId);

    await Promise.all(
      LEVELS.map(level =>
        this._fetch(`collections/${COLLECTION(level)}/points/delete`, "POST", {
          points: pointIds,
        })
      )
    );
  }

  async embedderVersion(): Promise<string> {
    return "qdrant/v1";
  }

  // ── Qdrant HTTP helpers ───────────────────────

  private async _collectionExists(name: string): Promise<boolean> {
    const resp = await this._fetch(`collections/${name}`, "GET");
    return resp.ok;
  }

  private async _createCollection(name: string): Promise<void> {
    await this._fetch(`collections/${name}`, "PUT", {
      vectors: {
        size: this.dims,
        distance: "Cosine",
      },
    });
  }

  private async _upsertPoint(collection: string, point: QdrantPoint): Promise<void> {
    await this._fetch(`collections/${collection}/points`, "PUT", {
      points: [point],
    });
  }

  private async _fetch(path: string, method: string, body?: unknown): Promise<Response> {
    const resp = await fetch(`${this.baseUrl}/${path}`, {
      method,
      headers: { "Content-Type": "application/json" },
      body: body !== undefined ? JSON.stringify(body) : null,
    });

    if (!resp.ok && method !== "GET") {
      const text = await resp.text().catch(() => "");
      throw new Error(`Qdrant ${method} ${path} failed: ${resp.status} ${text}`);
    }

    return resp;
  }
}

// ─────────────────────────────────────────────
// Qdrant uses numeric point IDs.
// We hash the UUID obs_id to a stable integer.
// Collision probability for 2^53 range is negligible.
// ─────────────────────────────────────────────

function hashId(id: string): number {
  let hash = 0;
  for (let i = 0; i < id.length; i++) {
    hash = Math.imul(31, hash) + id.charCodeAt(i);
    hash |= 0;
  }
  return Math.abs(hash);
}

interface QdrantPoint {
  id: number;
  vector: number[];
  payload: Record<string, unknown>;
}
