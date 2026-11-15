import type { IVectorStore, VectorQueryOpts } from "../../core/interfaces";
import type { EmbeddingMap, VectorMatch } from "../../core/types";

// ─────────────────────────────────────────────
// LanceDBStore — local vector store
// One table per palace level (mirrors VectorizeStore)
// Uses @lancedb/lancedb (zero-server, embedded)
// ─────────────────────────────────────────────

type Level = "root" | "wing" | "room" | "drawer";
const LEVELS: Level[] = ["root", "wing", "room", "drawer"];

export class LanceDBStore implements IVectorStore {
  private db: any = null;
  private tables: Map<Level, any> = new Map();

  constructor(private dir: string) { }

  // Lazy init — LanceDB opens on first use
  private async _init(): Promise<void> {
    if (this.db) return;
    const lancedb = await import("@lancedb/lancedb");
    this.db = await lancedb.connect(this.dir);

    for (const level of LEVELS) {
      try {
        this.tables.set(level, await this.db.openTable(`ginapse_${level}`));
      } catch {
        // Table doesn't exist yet — created on first insert
      }
    }
  }

  async insert(id: string, embeddings: EmbeddingMap): Promise<void> {
    await this._init();

    await Promise.all(
      LEVELS.map(async level => {
        const vector = embeddings[level];
        const record = { id: `${id}_${level}`, obs_id: id, vector, level };

        let table = this.tables.get(level);
        if (!table) {
          table = await this.db.createTable(`ginapse_${level}`, [record]);
          this.tables.set(level, table);
        } else {
          // Upsert: delete old, insert new
          await table.delete(`id = '${id}_${level}'`).catch(() => { });
          await table.add([record]);
        }
      })
    );
  }

  async query(
    embedding: number[],
    level: Level,
    opts: VectorQueryOpts,
  ): Promise<VectorMatch[]> {
    await this._init();

    const table = this.tables.get(level);
    if (!table) return [];

    const results = await table
      .search(embedding)
      .limit(opts.topK)
      .execute();

    return results
      .filter((r: any) => opts.threshold === undefined || r._distance <= (1 - opts.threshold))
      .map((r: any) => ({
        id: r.obs_id as string,
        score: 1 - r._distance, // LanceDB returns distance, we want similarity
        metadata: opts.returnMetadata ? { level: r.level } : undefined,
      }));
  }

  async delete(ids: string[]): Promise<void> {
    await this._init();

    for (const level of LEVELS) {
      const table = this.tables.get(level);
      if (!table) continue;

      const vectorIds = ids.map(id => `'${id}_${level}'`).join(", ");
      await table.delete(`id IN (${vectorIds})`).catch(() => { });
    }
  }

  async embedderVersion(): Promise<string> {
    return "lancedb/v1";
  }
}
