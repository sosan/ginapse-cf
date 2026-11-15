import type { IStore, IVectorStore, IEmbedder } from "./interfaces";
import type { Observation, ObservationDetail, TopicNode } from "./types";
import { ProjectTopology } from "./topology";
import { GraphRetriever } from "./graph-retrieval";
import { buildExcerpt } from "./utils";
import { IntentAnalyzer } from "./intent";

export interface HierarchicalOpts {
  project?: string;
  topK?: number;
  maxDepth?: number;
  detail?: ObservationDetail;
}

export interface HierarchicalResult {
  topic: TopicNode;
  observations: Observation[];
}

// v0.6 — HierarchicalRetriever: topic-first navigation that wraps GraphRetriever.
// Starts at high-centrality topics, descends into sub-topics only when intent
// signals depth (procedural / comparative / specific factual).
export class HierarchicalRetriever {
  private _analyzer = new IntentAnalyzer();

  constructor(
    private store: IStore,
    private topology: ProjectTopology,
    private vectors: IVectorStore,
    private embedder: IEmbedder,
  ) {}

  async retrieve(query: string, opts: HierarchicalOpts = {}): Promise<HierarchicalResult[]> {
    const project = opts.project ?? "all";
    const topK = opts.topK ?? 10;
    const maxDepth = opts.maxDepth ?? 2;
    const detail = opts.detail ?? "L1";

    const topology = await this.topology.compute(project);
    const intents = this._analyzer.analyze(query);
    const needsDepth = intents.some(i => i.type === "procedural" || i.type === "comparative" || i.type === "factual");
    const depth = needsDepth ? maxDepth : 1;

    const priority = this._buildPriorityQueue(topology.topics, intents, query);
    const results: HierarchicalResult[] = [];

    // Wrap GraphRetriever when depth is needed
    const graphRetriever = needsDepth
      ? new GraphRetriever(this.store, this.vectors, this.embedder)
      : null;

    for (const topic of priority) {
      const roomObs = await this.store.getObsByRoom(topic.room, project, topK);
      const obs = needsDepth
        ? await this._expandWithGraph(query, roomObs, depth, graphRetriever!)
        : roomObs;
      if (obs.length === 0) continue;
      results.push({ topic, observations: this._projectDetail(obs, detail) });
      if (results.length >= topK) break;
    }

    return results;
  }

  private _buildPriorityQueue(
    topics: TopicNode[],
    intents: { type: string; query: string }[],
    query: string,
  ): TopicNode[] {
    const q = query.toLowerCase();
    return [...topics]
      .map(topic => {
        const intentMatch = intents.some(intent => {
          const needle = intent.query.toLowerCase();
          return topic.room.toLowerCase().includes(needle) || needle.includes(topic.room.toLowerCase());
        });
        const keywordMatch = q.includes(topic.room.toLowerCase());
        const boost = intentMatch ? 0.5 : keywordMatch ? 0.2 : 0;
        return { topic, score: topic.centrality + boost };
      })
      .sort((a, b) => b.score - a.score)
      .map(item => item.topic);
  }

  private async _expandWithGraph(
    query: string,
    seed: Observation[],
    maxDepth: number,
    graphRetriever: GraphRetriever,
  ): Promise<Observation[]> {
    const graph = await graphRetriever.retrieve(query, {
      topK: seed.length * maxDepth,
      depth: maxDepth,
    });
    const seen = new Set(seed.map(o => o.id));
    const merged: Observation[] = [...seed];
    for (const g of graph) {
      if (seen.has(g.obs.id)) continue;
      seen.add(g.obs.id);
      merged.push(g.obs);
    }
    return merged;
  }

  private _projectDetail(observations: Observation[], detail: ObservationDetail): Observation[] {
    if (detail === "L0") return observations;
    return observations.map(obs => ({ ...obs, content: buildExcerpt(obs.content, detail === "L2" ? 80 : 150) }));
  }
}
