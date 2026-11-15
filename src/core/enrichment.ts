// ─────────────────────────────────────────────
// GraphEnrichmentPipeline — v0.5 cognitive architecture layer
// Background batch jobs: re-score inferred relations, detect model drift,
// extract historical rationale, refresh topology cache, optional re-embed.
// ─────────────────────────────────────────────

import type { IStore, IVectorStore, IEmbedder } from "./interfaces";
import type { Observation, Relation, RelationProvenance } from "./types";
import { cosineSim } from "./ginapse";
import { ProjectTopology } from "./topology";

export type EnrichmentJobType =
  | "rescore_relations"
  | "extract_rationale"
  | "refresh_topology"
  | "re_embed";

export interface EnrichmentJob {
  id: string;
  project: string;
  type: EnrichmentJobType;
  status: "pending" | "running" | "completed" | "failed";
  started_at: number | null;
  completed_at: number | null;
  processed: number;
  total: number;
  checkpoint: string | null;
  error: string | null;
}

const RESCORE_BATCH_SIZE = 50;
const REEMBED_BATCH_SIZE = 100;
const PATTERN_RATIONALE = /\b(because|porque|ya que|dado que|since|as)\b/i;
const RATIONALE_CONFIDENCE_THRESHOLD = 0.7;

export class GraphEnrichmentPipeline {
  // Only one job per project at a time
  private activeJobs = new Map<string, EnrichmentJob>();

  constructor(
    private store: IStore,
    private vectors: IVectorStore,
    private embedder: IEmbedder,
    private topology: ProjectTopology,
  ) { }

  // ─────────────────────────────────────────────
  // Job deduplication
  // ─────────────────────────────────────────────

  isJobActive(project: string): boolean {
    return this.activeJobs.has(project);
  }

  listActiveJobs(): EnrichmentJob[] {
    return [...this.activeJobs.values()];
  }

  // ─────────────────────────────────────────────
  // 3.2 — Detect model version change
  // Compare embedder version vs stored version
  // ─────────────────────────────────────────────

  async detectModelVersionChange(): Promise<{ currentVersion: string | null; drift: boolean }> {
    const currentVersion = this.embedder.modelId();
    let stored: string | null = null;
    try {
      stored = await this.vectors.embedderVersion();
    } catch { /* ignore */ }

    const drift = !!stored && !!currentVersion && stored !== currentVersion;
    return { currentVersion, drift };
  }

  // ─────────────────────────────────────────────
  // 3.3 — Re-score INFERRED relations
  // ─────────────────────────────────────────────

  async rescoreInferredRelations(project: string, job?: EnrichmentJob): Promise<{
    promoted: number;
    demoted: number;
    unchanged: number;
  }> {
    let promoted = 0, demoted = 0, unchanged = 0;

    // Fetch all INFERRED relations for the project
    const observations = await this.store.getAll({ project, limit: 100_000 });
    const seen = new Set<string>();

    for (const obs of observations) {
      if (job && job.status === "failed") break;
      const rels = await this.store.getRelations(obs.id);
      for (const rel of rels) {
        if (rel.provenance !== "INFERRED") continue;
        const key = `${rel.source_id}:${rel.target_id}`;
        if (seen.has(key)) continue;
        seen.add(key);

        // Recompute similarity
        const src = await this.store.getById(rel.source_id);
        const tgt = await this.store.getById(rel.target_id);
        if (!src || !tgt) continue;

        let newConfidence: number;
        try {
          const srcEmb = (await this.embedder.embed(src)).drawer;
          const tgtEmb = (await this.embedder.embed(tgt)).drawer;
          newConfidence = cosineSim(srcEmb, tgtEmb);
        } catch {
          continue;
        }

        const oldConfidence = rel.confidence ?? rel.strength;
        let newProvenance: RelationProvenance = rel.provenance ?? "INFERRED";
        if (newConfidence >= 0.90 && oldConfidence < 0.90) {
          newProvenance = "EXTRACTED";
          promoted++;
        } else if (newConfidence < 0.70 && oldConfidence >= 0.70) {
          newProvenance = "AMBIGUOUS";
          demoted++;
        } else {
          unchanged++;
        }

        await this.store.saveRelation({
          ...rel,
          confidence: newConfidence,
          strength: newConfidence,
          provenance: newProvenance,
          created_at: Date.now(),
        });

        if (job) {
          job.processed++;
          if (job.processed % RESCORE_BATCH_SIZE === 0) {
            job.checkpoint = key;
          }
        }
      }
    }

    return { promoted, demoted, unchanged };
  }

  // ─────────────────────────────────────────────
  // 3.4 — Extract historical rationale (opt-in)
  // ─────────────────────────────────────────────

  async extractHistoricalRationale(project: string, job?: EnrichmentJob): Promise<{ extracted: number }> {
    let extracted = 0;
    const observations = await this.store.getAll({ project, limit: 100_000 });
    for (const obs of observations) {
      if (job && job.status === "failed") break;
      const match = PATTERN_RATIONALE.exec(obs.content);
      if (!match) continue;

      // Skip if already has a rationale_for relation
      const rels = await this.store.getRelations(obs.id);
      if (rels.some(r => r.type === "rationale_for")) continue;

      const reason = obs.content.slice(match.index).trim();
      if (reason.length < 10) continue;

      const rationaleObs = await this._saveRationaleObservation(reason, obs);
      if (!rationaleObs) continue;

      await this.store.saveRelation({
        source_id: rationaleObs.id,
        target_id: obs.id,
        type: "rationale_for",
        strength: RATIONALE_CONFIDENCE_THRESHOLD,
        evidence: `pattern (retroactive): ${match[1]}`,
        created_at: Date.now(),
        provenance: "INFERRED",
        confidence: RATIONALE_CONFIDENCE_THRESHOLD,
        extractor: "pattern-regex-retro",
      });
      extracted++;

      if (job) job.processed++;
    }
    return { extracted };
  }

  private async _saveRationaleObservation(reason: string, target: Observation): Promise<Observation | null> {
    const trimmed = reason.slice(0, 500);
    const rationaleHash = await this._hashContent(trimmed);
    const existing = await this.store.findByHash(rationaleHash, target.project, 0);
    if (existing) return existing;

    const obs: Observation = {
      id: this._generateId(),
      title: trimmed.slice(0, 80),
      type: "rationale",
      content: trimmed,
      verbatim: null,
      topic_key: null,
      scope: target.scope,
      project: target.project,
      room: target.room,
      session_id: target.session_id,
      agent: target.agent,
      prompt_context: null,
      privacy: target.privacy,
      content_hash: rationaleHash,
      strength: 1.0,
      access_count: 0,
      last_accessed: Date.now(),
      archived_at: null,
      saliency: 0.55,
      pinned: false,
      relation_degree: 0,
      contradiction_count: 0,
      project_centrality: 0,
      evidence_count: 1,
      merged_from: null,
      duplicate_count: 0,
      revision_count: 0,
      last_seen_at: null,
      deleted_at: null,
      created_at: Date.now(),
      updated_at: Date.now(),
      superseded_by: null,
    };
    await this.store.save(obs);
    return obs;
  }

  // ─────────────────────────────────────────────
  // 3.5 — Refresh topology cache in background
  // ─────────────────────────────────────────────

  async refreshTopologyCache(project: string): Promise<void> {
    await this.topology.computeWithRelations(project, true);
    await this.topology.computeGrowthWithBeliefs(project, true);
  }

  // ─────────────────────────────────────────────
  // 3.6 — Optional re-embed observations (only when drift is real)
  // ─────────────────────────────────────────────

  async reEmbedObservations(project: string, ratePerSec: number = 5, job?: EnrichmentJob): Promise<{ reEmbedded: number }> {
    const { drift } = await this.detectModelVersionChange();
    if (!drift) {
      // Not drifting: do nothing
      if (job) job.status = "completed";
      return { reEmbedded: 0 };
    }

    const observations = await this.store.getAll({ project, limit: 100_000 });
    if (job) job.total = observations.length;

    let reEmbedded = 0;
    const rateMs = 1000 / Math.max(ratePerSec, 0.1);
    let lastTick = Date.now();

    for (let i = 0; i < observations.length; i += REEMBED_BATCH_SIZE) {
      if (job && job.status === "failed") break;

      const batch = observations.slice(i, i + REEMBED_BATCH_SIZE);
      for (const obs of batch) {
        try {
          const newEmb = await this.embedder.embed(obs);
          await this.vectors.insert(obs.id, newEmb);
          reEmbedded++;
          if (job) job.processed++;

          // Rate limit
          const now = Date.now();
          const elapsed = now - lastTick;
          if (elapsed < rateMs) await new Promise(r => setTimeout(r, rateMs - elapsed));
          lastTick = Date.now();
        } catch { /* skip on failure */ }
      }

      if (job) job.checkpoint = batch[batch.length - 1]?.id ?? null;
    }

    return { reEmbedded };
  }

  // ─────────────────────────────────────────────
  // Job runner
  // ─────────────────────────────────────────────

  async runJob(project: string, type: EnrichmentJobType, ratePerSec?: number): Promise<EnrichmentJob> {
    if (this.activeJobs.has(project)) {
      throw new Error(`Another enrichment job is already running for project "${project}"`);
    }
    const job: EnrichmentJob = {
      id: this._generateId(),
      project,
      type,
      status: "running",
      started_at: Date.now(),
      completed_at: null,
      processed: 0,
      total: 0,
      checkpoint: null,
      error: null,
    };
    this.activeJobs.set(project, job);

    try {
      switch (type) {
        case "rescore_relations":
          await this.rescoreInferredRelations(project, job);
          break;
        case "extract_rationale":
          await this.extractHistoricalRationale(project, job);
          break;
        case "refresh_topology":
          await this.refreshTopologyCache(project);
          break;
        case "re_embed":
          await this.reEmbedObservations(project, ratePerSec ?? 5, job);
          break;
      }
      job.status = "completed";
    } catch (err: any) {
      job.status = "failed";
      job.error = err?.message ?? String(err);
    } finally {
      job.completed_at = Date.now();
      this.activeJobs.delete(project);
    }

    return job;
  }

  // ─────────────────────────────────────────────
  // Helpers
  // ─────────────────────────────────────────────

  private async _hashContent(content: string): Promise<string> {
    const enc = new TextEncoder().encode(content);
    const buf = await crypto.subtle.digest("SHA-256", enc);
    return [...new Uint8Array(buf)].map(b => b.toString(16).padStart(2, "0")).join("").slice(0, 16);
  }

  private _generateId(): string {
    if (typeof crypto.randomUUID === "function") return crypto.randomUUID();
    return `enrich-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
  }
}
