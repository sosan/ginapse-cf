import type { IVectorStore, VectorQueryOpts } from "../../core/interfaces";
import type { EmbeddingMap, VectorMatch } from "../../core/types";

// ─────────────────────────────────────────────
// VectorizeStore — Cloudflare Vectorize adapter
// One index per palace level (wing/room/drawer/root)
// ─────────────────────────────────────────────

interface VectorizeIndexes {
  root: VectorizeIndex;
  wing: VectorizeIndex;
  room: VectorizeIndex;
  drawer: VectorizeIndex;
}

export class VectorizeStore implements IVectorStore {
  constructor(private indexes: VectorizeIndexes) { }

  // Insert embeddings across all 4 levels
  async insert(id: string, embeddings: EmbeddingMap): Promise<void> {
    await Promise.all([
      this.indexes.root.insert([{
        id: `${id}_root`,
        values: embeddings.root,
        metadata: { obs_id: id, level: "root" },
      }]),
      this.indexes.wing.insert([{
        id: `${id}_wing`,
        values: embeddings.wing,
        metadata: { obs_id: id, level: "wing" },
      }]),
      this.indexes.room.insert([{
        id: `${id}_room`,
        values: embeddings.room,
        metadata: { obs_id: id, level: "room" },
      }]),
      this.indexes.drawer.insert([{
        id: `${id}_drawer`,
        values: embeddings.drawer,
        metadata: { obs_id: id, level: "drawer" },
      }]),
    ]);
  }

  // Query a specific palace level — returns obs_id (not vector id)
  async query(
    embedding: number[],
    level: "root" | "wing" | "room" | "drawer",
    opts: VectorQueryOpts,
  ): Promise<VectorMatch[]> {
    const index = this.indexes[level];

    const result = await index.query(embedding, {
      topK: opts.topK,
      returnMetadata: opts.returnMetadata ? "all" : "none",
    });

    return result.matches
      .filter(m => opts.threshold === undefined || m.score >= opts.threshold)
      .map(m => ({
        // Extract original obs_id from suffixed vector id
        id: (m.metadata?.obs_id as string) ?? m.id.replace(`_${level}`, ""),
        score: m.score,
        metadata: m.metadata as Record<string, unknown>,
      }));
  }

  // Delete vectors for an observation from all levels
  async delete(ids: string[]): Promise<void> {
    const levels = ["root", "wing", "room", "drawer"] as const;
    await Promise.all(
      levels.map(level =>
        this.indexes[level].deleteByIds(ids.map(id => `${id}_${level}`))
      )
    );
  }

  async embedderVersion(): Promise<string> {
    return "vectorize/v1";
  }
}
