import type { IStore } from "./interfaces";
import type { Belief, Observation, Relation, Session } from "./types";

export const CURRENT_PACK_VERSION = "0.6";

export interface GinapsePack {
  pack_version: string;
  exported_by: string;
  exported_at: number;
  project: string;
  observations: Observation[];
  relations: Relation[];
  beliefs: Belief[];
  sessions: Session[];
}

export interface ImportResult {
  imported: number;
  merged: number;
  relations: number;
  beliefs: number;
  sessions: number;
}

export class ProjectPackSerializer {
  constructor(private store: IStore) {}

  async export(project: string): Promise<GinapsePack> {
    const observations = await this.store.getAll({ project, limit: 1_000_000 });
    const relations: Relation[] = [];
    const seenRelations = new Set<string>();
    for (const obs of observations) {
      const rels = await this.store.getRelations(obs.id);
      for (const rel of rels) {
        const key = `${rel.source_id}->${rel.target_id}:${rel.type}`;
        if (seenRelations.has(key)) continue;
        seenRelations.add(key);
        relations.push(rel);
      }
    }
    const beliefs = await this.store.listBeliefs(project, 0);
    // Sessions: we don't have a list method yet, so reconstruct via context queries
    return {
      pack_version: CURRENT_PACK_VERSION,
      exported_by: "ginapse",
      exported_at: Date.now(),
      project,
      observations,
      relations,
      beliefs,
      sessions: [],
    };
  }

  async import(pack: GinapsePack, targetProject?: string): Promise<ImportResult> {
    const project = targetProject ?? pack.project;
    const migrated = await maybeMigrate(pack);
    let imported = 0;
    let merged = 0;
    let relations = 0;
    let beliefs = 0;

    for (const obs of migrated.observations) {
      const tagged: Observation = { ...obs, project };
      const existing = await this.store.findByHash(tagged.content_hash, project, 0);
      if (existing) {
        await this.store.reinforce(existing.id);
        merged++;
        continue;
      }
      const existingByTopic = tagged.topic_key
        ? await this.store.findByTopicKey(tagged.topic_key, project, tagged.scope ?? "project")
        : null;
      if (existingByTopic) {
        await this.store.update(existingByTopic.id, {
          evidence_count: (existingByTopic.evidence_count ?? 1) + 1,
          merged_from: existingByTopic.merged_from ?? existingByTopic.id,
          updated_at: Date.now(),
        });
        merged++;
        continue;
      }
      await this.store.save(tagged);
      imported++;
    }

    for (const rel of migrated.relations) {
      await this.store.saveRelation({ ...rel });
      relations++;
    }

    for (const belief of migrated.beliefs) {
      await this.store.saveBelief({ ...belief, project, updated_at: Date.now() });
      beliefs++;
    }

    return { imported, merged, relations, beliefs, sessions: 0 };
  }
}

interface MigrationEntry {
  from: string;
  to: string;
  apply: (pack: GinapsePack) => GinapsePack;
}

const MIGRATIONS: MigrationEntry[] = [
  {
    from: "0.5",
    to: CURRENT_PACK_VERSION,
    apply: pack => pack, // 0.5 → 0.6 is structurally compatible; inline annotations no-op
  },
];

export async function maybeMigrate(pack: GinapsePack): Promise<GinapsePack> {
  let current = pack;
  for (const migration of MIGRATIONS) {
    if (current.pack_version === migration.from) {
      current = migration.apply(current);
      current.pack_version = migration.to;
    }
  }
  return current;
}
