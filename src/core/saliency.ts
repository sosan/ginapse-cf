import type { Observation, ObsType } from "./types";

export const TYPE_SALIENCY: Record<ObsType, number> = {
  architecture: 0.90, decision: 0.80, config: 0.75,
  pattern: 0.65, bugfix: 0.55, learning: 0.45, discovery: 0.35,
  rationale: 0.60,
};

const WEIGHTS = {
  type_weight: 0.30, relation_degree: 0.25, project_centrality: 0.20,
  revision_count: 0.12, evidence_count: 0.08, contradiction_count: 0.05
} as const;

export interface SaliencySignals {
  type_weight: number; relation_degree: number; contradiction_count: number;
  project_centrality: number; revision_count: number; evidence_count: number;
}

export class SaliencyEngine {
  compute(obs: Observation, _projectTopicCount = 1): number {
    if (obs.pinned) return 1.0;
    return this.score(this.extractSignals(obs));
  }
  score(s: SaliencySignals): number {
    const n = {
      type_weight: s.type_weight,
      relation_degree: this._n(s.relation_degree, 0, 20),
      project_centrality: s.project_centrality,
      revision_count: this._n(s.revision_count, 0, 10),
      evidence_count: this._n(s.evidence_count, 0, 10),
      contradiction_count: this._n(s.contradiction_count, 0, 5),
    };
    return Math.min(1.0, Math.max(0.0,
      n.type_weight * WEIGHTS.type_weight + n.relation_degree * WEIGHTS.relation_degree +
      n.project_centrality * WEIGHTS.project_centrality + n.revision_count * WEIGHTS.revision_count +
      n.evidence_count * WEIGHTS.evidence_count + n.contradiction_count * WEIGHTS.contradiction_count
    ));
  }
  extractSignals(obs: Observation): SaliencySignals {
    return {
      type_weight: TYPE_SALIENCY[obs.type] ?? 0.5, relation_degree: obs.relation_degree,
      contradiction_count: obs.contradiction_count, project_centrality: obs.project_centrality,
      revision_count: obs.revision_count, evidence_count: obs.evidence_count
    };
  }
  shouldArchive(obs: Observation, decayThreshold: number, saliencyThreshold = 0.3): boolean {
    if (obs.pinned) return false;
    return obs.strength < decayThreshold && obs.saliency < saliencyThreshold;
  }
  private _n(v: number, min: number, max: number): number {
    return Math.min(1.0, Math.max(0.0, (v - min) / Math.max(max - min, 1)));
  }
}

export const saliencyEngine = new SaliencyEngine();
