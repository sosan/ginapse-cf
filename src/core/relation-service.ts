import type { IStore, IVectorStore } from "./interfaces";
import type { Relation, RelationProvenance, RelationType } from "./types";
import { generateId } from "./utils";

export interface LinkInput {
  source_id: string;
  target_id: string;
  type: RelationType;
  strength?: number;
  evidence?: string;
  provenance?: RelationProvenance;
}

export interface UnlinkResult {
  removed: number;
}

// v0.6 — explicit relation API. Replaces implicit-only relation creation
// surfaced by mem_search enrichment.
export class RelationService {
  constructor(
    private store: IStore,
    private vectors: IVectorStore,
  ) {}

  async link(input: LinkInput): Promise<Relation> {
    if (input.source_id === input.target_id) {
      throw new Error("source and target must differ");
    }
    const existing = await this.store.findRelation(input.source_id, input.target_id, input.type);
    if (existing) {
      const updated: Relation = {
        ...existing,
        strength: input.strength ?? existing.strength,
        evidence: input.evidence ?? existing.evidence,
      };
      await this.store.updateRelation(updated);
      return updated;
    }
    const now = Date.now();
    const rel: Relation = {
      source_id: input.source_id,
      target_id: input.target_id,
      type: input.type,
      strength: input.strength ?? 0.5,
      evidence: input.evidence ?? "",
      created_at: now,
      provenance: input.provenance ?? "USER",
    };
    await this.store.saveRelation(rel);
    return rel;
  }

  async unlink(source_id: string, target_id: string): Promise<UnlinkResult> {
    const rels = await this.store.findRelationsBetween(source_id, target_id);
    let removed = 0;
    for (const rel of rels) {
      // Relations are keyed by (source_id, target_id, type) — no id field on the model.
      await this.store.deleteRelation(rel.source_id, rel.target_id, rel.type);
      removed++;
    }
    return { removed };
  }

  async listFor(obsId: string): Promise<Relation[]> {
    return this.store.getRelations(obsId);
  }
}
