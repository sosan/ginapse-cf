// ─────────────────────────────────────────────
// MemoryNavigator — v0.5 cognitive architecture layer
// Free-text structural/rationale question answering for projects.
// Routes natural-language questions to topology/growth/rationale engines.
// ─────────────────────────────────────────────

import type { IStore } from "./interfaces";
import type { Observation, Relation, Belief } from "./types";
import { ProjectTopology } from "./topology";
import type { TopologyResult, GrowthResult } from "./topology";

export type NavigatorQuery =
  | "main topics"
  | "central topics"
  | "what are the main topics"
  | "missing"
  | "what's missing"
  | "knowledge gaps"
  | "evolved"
  | "growth"
  | "evolution"
  | "how has this evolved"
  | "why"
  | "rationale"
  | "unsure"
  | "uncertain"
  | "low confidence"
  | "contradictions";

export interface NavigatorResult {
  query: string;
  matched_intent: NavigatorQuery | "general";
  project: string;
  answer: string;
  data?: unknown;
}

export class MemoryNavigator {
  constructor(
    private store: IStore,
    private topology: ProjectTopology,
  ) { }

  // ─────────────────────────────────────────────
  // Intent routing
  // ─────────────────────────────────────────────

  private routeIntent(question: string): NavigatorQuery | "general" {
    const q = question.toLowerCase().trim();
    if (/^(what.*main|main.*topic|central.*topic|principal.*topic)/.test(q)) {
      return "main topics";
    }
    if (/^(what.*missing|missing|knowledge gap|gap)/.test(q)) {
      return "missing";
    }
    if (/^(how.*evolv|evolution|growth|over time|timeline)/.test(q)) {
      return "evolved";
    }
    if (/^(why|rationale|reason)/.test(q)) {
      return "why";
    }
    if (/^(what.*unsure|uncertain|low confidence|contradiction|conflict)/.test(q)) {
      return "unsure";
    }
    return "general";
  }

  // ─────────────────────────────────────────────
  // 5.7 — MCP entry point
  // ─────────────────────────────────────────────

  async ask(project: string, question: string, opts: {
    target?: string;       // optional obs id for "why?" — trace this observation's rationale
    refresh?: boolean;
  } = {}): Promise<NavigatorResult> {
    const intent = this.routeIntent(question);
    switch (intent) {
      case "main topics":
        return this._mainTopics(project, question, opts.refresh ?? false);
      case "missing":
        return this._missing(project, question, opts.refresh ?? false);
      case "evolved":
        return this._evolved(project, question, opts.refresh ?? false);
      case "why":
        return this._why(project, question, opts.target);
      case "unsure":
        return this._unsure(project, question, opts.refresh ?? false);
      default:
        return this._general(project, question);
    }
  }

  // ─────────────────────────────────────────────
  // 5.2 — Main / central topics
  // ─────────────────────────────────────────────

  private async _mainTopics(project: string, question: string, refresh: boolean): Promise<NavigatorResult> {
    const topology = await this.topology.computeWithRelations(project, refresh);
    const topics = topology.topics.slice(0, 10).map(t => ({
      room: t.room,
      obs_count: t.obs_count,
      frequency: t.frequency,
      centrality: t.centrality,
      avg_saliency: t.avg_saliency,
      belief_count: t.belief_count,
      last_activity: t.last_activity,
    }));
    const answer = topology.uses_frequency_fallback
      ? `Top topics by frequency (PageRank fallback — fewer than 20 cross-room relations): ${topics.map(t => `"${t.room}" (${(t.frequency * 100).toFixed(1)}%, n=${t.obs_count})`).join(", ")}.`
      : `Top topics by room-level PageRank: ${topics.map(t => `"${t.room}" (${t.centrality.toFixed(3)}, n=${t.obs_count})`).join(", ")}.`;
    return { query: question, matched_intent: "main topics", project, answer, data: topics };
  }

  // ─────────────────────────────────────────────
  // 5.3 — What's missing / knowledge gaps
  // ─────────────────────────────────────────────

  private async _missing(project: string, question: string, refresh: boolean): Promise<NavigatorResult> {
    const topology = await this.topology.computeWithRelations(project, refresh);
    const data = {
      knowledge_gaps: topology.knowledge_gaps,
      suggested_topics: topology.suggested_topics,
      orphaned_observations: topology.orphaned.length,
      contradiction_clusters: topology.contradiction_clusters.length,
    };
    const answer = topology.knowledge_gaps.length === 0 && topology.suggested_topics.length === 0
      ? `No missing topics detected. All rooms have sufficient coverage (>= 3 observations).`
      : `${topology.knowledge_gaps.length} sparse room(s); ${topology.suggested_topics.length} suggested topic(s); ${topology.orphaned.length} orphaned observation(s).`;
    return { query: question, matched_intent: "missing", project, answer, data };
  }

  // ─────────────────────────────────────────────
  // 5.4 — Evolution / growth
  // ─────────────────────────────────────────────

  private async _evolved(project: string, question: string, refresh: boolean): Promise<NavigatorResult> {
    const growth = await this.topology.computeGrowthWithBeliefs(project, refresh);
    const data = {
      knowledge_growth: growth.knowledge_growth,
      topic_evolution: growth.topic_evolution,
      stale_beliefs: growth.stale_beliefs,
      total_observations: growth.total_observations,
      total_beliefs: growth.total_beliefs,
    };
    const totalObsLast30 = growth.knowledge_growth.reduce((s, d) => s + d.obs_count, 0);
    const answer = `${growth.total_observations} observations, ${growth.total_beliefs} beliefs, ${totalObsLast30} new in last 30 days. ${growth.stale_beliefs.length} stale belief(s).`;
    return { query: question, matched_intent: "evolved", project, answer, data };
  }

  // ─────────────────────────────────────────────
  // 5.5 — Why / rationale trace
  // ─────────────────────────────────────────────

  private async _why(project: string, question: string, targetObsId?: string): Promise<NavigatorResult> {
    // If no target, return project-wide rationale coverage summary
    if (!targetObsId) {
      const topology = await this.topology.computeWithRelations(project);
      return {
        query: question,
        matched_intent: "why",
        project,
        answer: `Rationale coverage: ${(topology.rationale_coverage * 100).toFixed(1)}% of beliefs have explicit rationale chains.`,
        data: {
          rationale_coverage: topology.rationale_coverage,
          low_confidence_edges_count: topology.low_confidence_edges.length,
        },
      };
    }

    // Walk incoming rationale_for edges
    const target = await this.store.getById(targetObsId);
    if (!target) {
      return {
        query: question,
        matched_intent: "why",
        project,
        answer: `Observation ${targetObsId} not found.`,
        data: { target_obs_id: targetObsId },
      };
    }

    const chain: Array<{
      observation: { id: string; title: string; content: string; type: string };
      relation_provenance: string;
      relation_confidence: number;
      depth: number;
    }> = [];

    const visited = new Set<string>();
    const queue: Array<{ id: string; depth: number }> = [{ id: targetObsId, depth: 0 }];
    while (queue.length > 0) {
      const { id, depth } = queue.shift()!;
      if (visited.has(id) || depth > 5) continue;
      visited.add(id);

      const incoming = await this.store.getRelations(id);
      const rationaleRels = incoming.filter(r => r.type === "rationale_for");
      for (const rel of rationaleRels) {
        const reasonId = rel.source_id === id ? rel.target_id : rel.source_id;
        const reasonObs = await this.store.getById(reasonId);
        if (reasonObs && !reasonObs.deleted_at) {
          chain.push({
            observation: {
              id: reasonObs.id,
              title: reasonObs.title,
              content: reasonObs.content.slice(0, 200),
              type: reasonObs.type,
            },
            relation_provenance: rel.provenance ?? "INFERRED",
            relation_confidence: rel.confidence ?? rel.strength,
            depth: depth + 1,
          });
          queue.push({ id: reasonId, depth: depth + 1 });
        }
      }
    }

    const answer = chain.length === 0
      ? `No rationale_for edges found for observation "${target.title}".`
      : `Traced ${chain.length} rationale edge(s) for "${target.title}": ${chain.map(c => `"${c.observation.title}" (${c.relation_provenance}, c=${c.relation_confidence.toFixed(2)})`).join(" → ")}.`;

    return {
      query: question,
      matched_intent: "why",
      project,
      answer,
      data: {
        target: { id: target.id, title: target.title },
        chain,
      },
    };
  }

  // ─────────────────────────────────────────────
  // 5.6 — What are we unsure about
  // ─────────────────────────────────────────────

  private async _unsure(project: string, question: string, refresh: boolean): Promise<NavigatorResult> {
    const topology = await this.topology.computeWithRelations(project, refresh);
    const data = {
      low_confidence_edges: topology.low_confidence_edges.slice(0, 20),
      ambiguous_count: topology.low_confidence_edges.filter(e => e.provenance === "AMBIGUOUS").length,
      rationale_coverage: topology.rationale_coverage,
      contradiction_clusters: topology.contradiction_clusters,
    };
    const answer = `${data.low_confidence_edges.length} low-confidence edge(s) (${data.ambiguous_count} AMBIGUOUS); ${topology.contradiction_clusters.length} contradiction cluster(s); rationale coverage ${(topology.rationale_coverage * 100).toFixed(1)}%.`;
    return { query: question, matched_intent: "unsure", project, answer, data };
  }

  // ─────────────────────────────────────────────
  // General fallback
  // ─────────────────────────────────────────────

  private async _general(project: string, question: string): Promise<NavigatorResult> {
    const topology = await this.topology.computeWithRelations(project);
    return {
      query: question,
      matched_intent: "general",
      project,
      answer: `Project "${project}" has ${topology.total_observations} observations across ${topology.total_rooms} rooms. Try asking: "what are the main topics?", "what's missing?", "how has this evolved?", "why?", or "what are we unsure about?".`,
      data: {
        total_observations: topology.total_observations,
        total_rooms: topology.total_rooms,
      },
    };
  }
}
