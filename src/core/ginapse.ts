import type {
  IStore, IVectorStore, IEmbedder, IScheduler,
  StoreStats, SearchStrategy,
} from "./interfaces";
import type {
  Observation, Session, Relation, GraphNode,
  SearchResult, SaveResult, RelationType, RelationProvenance,
  MemSaveInput, MemSearchInput, MemUpdateInput,
  GraphOpts, EvalDataset, EvalResult, EvalQuestion,
  DecayConfig, ObsType, Belief, Episode, ConsolidationResult, ObservationDetail,
} from "./types";
import { ProjectTopology } from "./topology";
import type { TopologyResult, GrowthResult } from "./topology";
import { GraphEnrichmentPipeline } from "./enrichment";
import { MemoryNavigator } from "./navigator";
import type { IWorkingMemory } from "./working-memory";
import { DECAY_PROFILES } from "./types";
import { hybridV4 } from "./hybrid/index";
import { stripPrivate } from "./privacy";
import { hashObservation, buildRoom, buildExcerpt, generateId, obsURI, sessionURI, projectURI, roomURI } from "./utils";
import { ConsolidationPipeline } from "./consolidation";
import { EpisodeReconstructor } from "./episode";
import { GraphRetriever } from "./graph-retrieval";
import { HierarchicalRetriever } from "./hierarchical";
import { ProjectPackSerializer } from "./project-pack";
import { ProjectCompaction } from "./compaction";
import { RelationService } from "./relation-service";
import { IntentAnalyzer } from "./intent";
import type { RetrievalIntent } from "./intent";

const ROLLING_WINDOW_MS = 60 * 60 * 1000; // 1 hour dedup window

// ─────────────────────────────────────────────
// GinapseCore — the brain, environment-agnostic
// ─────────────────────────────────────────────

export class GinapseCore {
  private _graphRetriever: GraphRetriever;
  private _topology: ProjectTopology | null = null;
  private _enrichment: GraphEnrichmentPipeline | null = null;
  private _navigator: MemoryNavigator | null = null;
  private _compaction: ProjectCompaction | null = null;
  private _packSerializer: ProjectPackSerializer | null = null;
  private _relationService: RelationService | null = null;
  private _intentAnalyzer = new IntentAnalyzer();
  private _hierarchicalRetriever: HierarchicalRetriever | null = null;

  constructor(
    private store: IStore,
    private vectors: IVectorStore,
    private embedder: IEmbedder,
    private scheduler: IScheduler,
    private workingMemory?: IWorkingMemory,
  ) {
    this._consolidator = new ConsolidationPipeline(store, vectors, embedder);
    this._reconstructor = new EpisodeReconstructor(store, vectors);
    this._graphRetriever = new GraphRetriever(store, vectors, embedder);
    this._topology = new ProjectTopology(store, vectors);
    this._enrichment = new GraphEnrichmentPipeline(store, vectors, embedder, this._topology);
    this._navigator = new MemoryNavigator(store, this._topology);
    this._compaction = new ProjectCompaction(store, vectors, embedder);
    this._hierarchicalRetriever = new HierarchicalRetriever(store, this._topology, vectors, embedder);
    this._packSerializer = new ProjectPackSerializer(store);
    this._relationService = new RelationService(store, vectors);
  }

  private _consolidator: ConsolidationPipeline;
  private _reconstructor: EpisodeReconstructor;

  // ────────────────────────────────────────────
  // 1. mem_save
  // The most important tool. Agent decides what to save.
  // Returns immediately — embedding is async.
  // ────────────────────────────────────────────

  async mem_save(input: MemSaveInput): Promise<SaveResult & { conflicts?: string[] }> {
    // Strip private tags at layer 1 (before storage)
    const sanitized: MemSaveInput = {
      ...input,
      content: stripPrivate(input.content),
      verbatim: input.verbatim ? stripPrivate(input.verbatim) : undefined,
      prompt_context: input.prompt_context ? stripPrivate(input.prompt_context) : undefined,
    };

    const now = Date.now();
    const id = generateId();
    const room = buildRoom(sanitized.topic_key);
    const hash = await hashObservation(sanitized);

    // ── Topic key upsert ──────────────────────
    if (sanitized.topic_key) {
      const existing = await this.store.findByTopicKey(
        sanitized.topic_key,
        sanitized.project,
        sanitized.scope ?? "project",
      );
      if (existing) {
        return this.mem_update({
          id: existing.id,
          title: sanitized.title,
          content: sanitized.content,
          verbatim: sanitized.verbatim,
          type: sanitized.type,
        });
      }
    }

    // ── Rolling dedup ─────────────────────────
    const dupe = await this.store.findByHash(hash, sanitized.project, now - ROLLING_WINDOW_MS);
    if (dupe) {
      await this.store.update(dupe.id, {
        duplicate_count: dupe.duplicate_count + 1,
        last_seen_at: now,
        updated_at: now,
      });
      return { id: dupe.id, status: "duplicate" };
    }

    // ── Persist ───────────────────────────────
    const obs: Observation = {
      id,
      title: sanitized.title,
      type: sanitized.type,
      content: sanitized.content,
      verbatim: sanitized.verbatim ?? null,
      topic_key: sanitized.topic_key ?? null,
      scope: sanitized.scope ?? "project",
      project: sanitized.project,
      room,
      session_id: sanitized.session_id,
      agent: sanitized.agent ?? null,
      prompt_context: sanitized.prompt_context ?? null,
      privacy: sanitized.privacy ?? "public",
      content_hash: hash,
      strength: 1.0,
      access_count: 0,
      last_accessed: now,
      archived_at: null,
      saliency: 0.5,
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
      created_at: now,
      updated_at: now,
      superseded_by: null,
    };

    const result = await this.store.save(obs);

    // ── Async: embed + index + detect relations ─
    this.scheduler.schedule(async () => {
      const sanitizedForEmbed = {
        ...obs,
        // Layer 2: never embed private content
        content: stripPrivate(obs.content),
        verbatim: obs.verbatim ? stripPrivate(obs.verbatim) : null,
        prompt_context: null, // never embed prompt context
      };

      const embeddings = await this.embedder.embed(sanitizedForEmbed);
      await this.vectors.insert(id, embeddings);
      await this._detectRelations(obs, embeddings.drawer);
    });

    // ── v0.5 — Rationale handling ────────────
    const hasExplicitRationale = sanitized.rationale && (Array.isArray(sanitized.rationale) ? sanitized.rationale.length > 0 : sanitized.rationale.length > 0);
    if (hasExplicitRationale || sanitized.extract_rationale === true) {
      this.scheduler.schedule(async () => {
        await this._attachRationale(obs, sanitized.rationale, sanitized.extract_rationale === true);
      });
    }

    return result;
  }

  // v0.5 — Attach rationale observation(s) and rationale_for relation(s)
  private async _attachRationale(
    target: Observation,
    rationale: string | string[] | undefined,
    optInPatternExtraction: boolean,
  ): Promise<void> {
    const explicitReasons = rationale === undefined ? [] : Array.isArray(rationale) ? rationale : [rationale];
    for (const reasonText of explicitReasons) {
      const trimmed = reasonText.trim();
      if (!trimmed) continue;

      // Find or create rationale observation (dedupe by hash)
      const rationaleHash = await hashObservation({
        title: trimmed.slice(0, 80),
        content: trimmed,
        type: "rationale",
        project: target.project,
        session_id: target.session_id,
      });
      const existing = await this.store.findByHash(rationaleHash, target.project, 0);
      let rationaleId: string;
      if (existing) {
        rationaleId = existing.id;
      } else {
        const rationaleObs: Observation = {
          id: generateId(),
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
          saliency: 0.6,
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
        await this.store.save(rationaleObs);
        rationaleId = rationaleObs.id;

        // Embed + index rationale observation
        this.scheduler.schedule(async () => {
          try {
            const embs = await this.embedder.embed(rationaleObs);
            await this.vectors.insert(rationaleObs.id, embs);
          } catch { /* ignore */ }
        });
      }

      // Create rationale_for relation (USER provenance, confidence 1.0)
      await this.store.saveRelation({
        source_id: rationaleId,
        target_id: target.id,
        type: "rationale_for",
        strength: 1.0,
        evidence: "explicit rationale provided by agent",
        created_at: Date.now(),
        provenance: "USER",
        confidence: 1.0,
        extractor: "manual",
      });
    }

    // Pattern extraction (opt-in only)
    if (optInPatternExtraction) {
      const patterns = /\b(because|porque|ya que|dado que|since|as)\b/i;
      const match = patterns.exec(target.content);
      if (match) {
        const reason = target.content.slice(match.index).trim();
        const rationaleHash = await hashObservation({
          title: reason.slice(0, 80),
          content: reason,
          type: "rationale",
          project: target.project,
          session_id: target.session_id,
        });
        const existing = await this.store.findByHash(rationaleHash, target.project, 0);
        if (!existing) {
          const rationaleObs: Observation = {
            id: generateId(),
            title: reason.slice(0, 80),
            type: "rationale",
            content: reason,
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
            saliency: 0.5,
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
          await this.store.save(rationaleObs);

          this.scheduler.schedule(async () => {
            try {
              const embs = await this.embedder.embed(rationaleObs);
              await this.vectors.insert(rationaleObs.id, embs);
            } catch { /* ignore */ }
          });

          // Pattern-extracted rationale: INFERRED with low confidence
          await this.store.saveRelation({
            source_id: rationaleObs.id,
            target_id: target.id,
            type: "rationale_for",
            strength: 0.7,
            evidence: `pattern: ${match[1]}`,
            created_at: Date.now(),
            provenance: "INFERRED",
            confidence: 0.7,
            extractor: "pattern-regex",
          });
        }
      }
    }
  }

  // ────────────────────────────────────────────
  // 2. mem_update
  // ────────────────────────────────────────────

  async mem_update(input: MemUpdateInput): Promise<SaveResult> {
    const patch: Partial<Observation> = {
      ...input,
      updated_at: Date.now(),
    };

    const existing = await this.store.getById(input.id);
    if (!existing) throw new Error(`Observation ${input.id} not found`);

    patch.revision_count = existing.revision_count + 1;

    await this.store.update(input.id, patch);

    // Re-embed on content change
    if (input.content || input.verbatim) {
      this.scheduler.schedule(async () => {
        const updated = await this.store.getById(input.id);
        if (!updated) return;
        const embeddings = await this.embedder.embed(updated);
        await this.vectors.insert(input.id, embeddings);
      });
    }

    return { id: input.id, status: "updated" };
  }

  // ────────────────────────────────────────────
  // 3. mem_delete
  // ────────────────────────────────────────────

  async mem_delete(id: string, hard = false): Promise<void> {
    await this.store.delete(id, hard);
    if (hard) await this.vectors.delete([id]);
  }

  // ────────────────────────────────────────────
  // 4. mem_search — progressive disclosure layer 1
  // Hybrid v4: FTS5 + semantic + temporal + preference + decay
  // v0.3: optionally returns Episode instead of flat results
  // ────────────────────────────────────────────

  async mem_search(input: MemSearchInput): Promise<CompactResult[] | Episode> {
    const intents = this._intentAnalyzer.analyze(input.query);
    const useMultiIntent = intents.length > 1 || intents[0]?.type !== "factual";
    const results = useMultiIntent
      ? await this._searchIntents(input, intents)
      : await this._searchSingleQuery(input.query, input);

    // Reinforce retrieved memories (spaced repetition, async)
    this.scheduler.schedule(async () => {
      await Promise.all(results.map(r => this.store.reinforce(r.obs.id)));
      const types = [...new Set(results.map(r => r.obs.type))];
      if (input.project) {
        await this.store.logSearch(input.query, input.project, types);
      }
    });

    // v0.7: room-scoped post-filter (OpenViking directory-scoped search)
    const roomFiltered = input.room ? results.filter(r => r.obs.room === input.room) : results;

    const compact = roomFiltered.map(r => this._formatCompact(r.obs, input.detail ?? "L1", {
      score: r.score,
      relation_context: r.relation_context,
    }));

    // v0.3: expand to Episode if requested
    if (input.expand_episode === true && roomFiltered.length > 0) {
      return this._reconstructor.reconstruct(roomFiltered[0].obs);
    }

    return compact;
  }

  // v0.3 episodic retrieval (flat results, bypasses episode reconstruction)
  async mem_searchFlat(input: MemSearchInput): Promise<CompactResult[]> {
    const queryEmbedding = await this.embedder.embedQuery(input.query, { level: "drawer" });
    let results = await hybridV4({
      query: input.query,
      queryEmbedding,
      project: input.project,
      store: this.store,
      vectors: this.vectors,
      limit: input.limit ?? 10,
    });
    // v0.7: room-scoped post-filter
    if (input.room) results = results.filter(r => r.obs.room === input.room);
    return results.map(r => this._formatCompact(r.obs, input.detail ?? "L1", { score: r.score }));
  }

  // ────────────────────────────────────────────
  // v0.6 — Intent-driven retrieval helpers
  // ────────────────────────────────────────────

  private async _searchSingleQuery(
    query: string,
    input: MemSearchInput,
  ): Promise<Array<{ obs: Observation; score: number; sources: SearchResult["sources"]; relation_context?: string }>> {
    const useGraph = process.env.GRAPH_RETRIEVAL_ENABLED !== "false";
    if (useGraph) {
      const graphResults = await this._graphRetriever.retrieve(query, {
        project: input.project,
        topK: input.limit ?? 10,
      });
      return graphResults.map(r => ({
        obs: r.obs,
        score: r.score,
        sources: r.sources as SearchResult["sources"],
        relation_context: r.relation_context,
      }));
    }
    const queryEmbedding = await this.embedder.embedQuery(query, { level: "drawer" });
    const hybridResults = await hybridV4({
      query,
      queryEmbedding,
      project: input.project,
      store: this.store,
      vectors: this.vectors,
      limit: input.limit ?? 10,
    });
    return hybridResults.map(r => ({
      obs: r.obs,
      score: r.score,
      sources: r.sources,
    }));
  }

  private async _searchIntents(
    input: MemSearchInput,
    intents: RetrievalIntent[],
  ): Promise<Array<{ obs: Observation; score: number; sources: SearchResult["sources"]; relation_context?: string }>> {
    const perIntent = Math.max(2, Math.ceil((input.limit ?? 10) / Math.max(1, intents.length)));
    const buckets = await Promise.all(
      intents.map(async intent => {
        const items = await this._dispatchIntent(intent, input, perIntent);
        return items.map(item => ({ ...item, priority: intent.priority }));
      }),
    );

    const seen = new Map<string, { obs: Observation; score: number; sources: SearchResult["sources"]; relation_context?: string }>();
    for (const bucket of buckets) {
      for (const item of bucket) {
        const existing = seen.get(item.obs.id);
        if (!existing || item.score > existing.score) {
          seen.set(item.obs.id, item);
        }
      }
    }

    // Re-rank by composite: semantic (score) + intent_priority + recency
    const now = Date.now();
    return [...seen.values()].sort((a, b) => {
      const recencyA = 1 - Math.min(1, (now - a.obs.created_at) / (30 * 24 * 60 * 60 * 1000));
      const recencyB = 1 - Math.min(1, (now - b.obs.created_at) / (30 * 24 * 60 * 60 * 1000));
      return (b.score * 0.6 + recencyB * 0.4) - (a.score * 0.6 + recencyA * 0.4);
    }).slice(0, input.limit ?? 10);
  }

  private async _dispatchIntent(
    intent: RetrievalIntent,
    input: MemSearchInput,
    perIntent: number,
  ): Promise<Array<{ obs: Observation; score: number; sources: SearchResult["sources"]; relation_context?: string }>> {
    const subInput: MemSearchInput = { ...input, query: intent.query, limit: perIntent, expand_episode: false };
    if (intent.type === "temporal") {
      const from = Date.now() - 30 * 24 * 60 * 60 * 1000;
      const recent = await this.store.getByTimeRange(input.project ?? "all", from, Date.now());
      return recent.slice(0, perIntent).map(obs => ({
        obs,
        score: 0.7,
        sources: ["temporal" as const],
      }));
    }
    if (intent.type === "exploratory") {
      const topology = this._topology;
      if (!topology) return this._searchSingleQuery(intent.query, subInput);
      const result = await topology.compute(input.project ?? "all");
      const top = result.topics.slice(0, 5);
      const expanded: Array<{ obs: Observation; score: number; sources: SearchResult["sources"]; relation_context?: string }> = [];
      for (const topic of top) {
        const roomObs = await this.store.getObsByRoom(topic.room, input.project ?? "all", 3);
        for (const obs of roomObs) {
          expanded.push({ obs, score: topic.centrality, sources: ["centrality" as const] });
        }
      }
      return expanded.slice(0, perIntent);
    }
    return this._searchSingleQuery(intent.query, subInput);
  }

  // ────────────────────────────────────────────
  // 5. mem_get_observation — progressive disclosure layer 3
  // Full untruncated content + verbatim (MemPalace layer)
  // ────────────────────────────────────────────

  async mem_get_observation(input: string | { id: string; detail?: ObservationDetail }): Promise<Observation | CompactResult | null> {
    const id = typeof input === "string" ? input : input.id;
    const detail = typeof input === "string" ? "L0" : input.detail ?? "L0";
    const obs = await this.store.getById(id);
    if (obs) this.scheduler.schedule(() => this.store.reinforce(id));
    if (!obs) return null;
    if (detail === "L0") return obs;
    return this._formatCompact(obs, detail, { score: 1.0 });
  }

  // ────────────────────────────────────────────
  // 6. mem_timeline — progressive disclosure layer 2
  // Chronological context around an observation
  // ────────────────────────────────────────────

  async mem_timeline(obsId: string): Promise<CompactResult[]> {
    const obs = await this.store.getById(obsId);
    if (!obs) throw new Error(`Observation ${obsId} not found`);

    const timeline = await this.store.timeline(obs.session_id);

    return timeline.map(o => this._formatCompact(o, "L1", { score: o.id === obsId ? 1.0 : 0.5 }));
  }

  // ────────────────────────────────────────────
  // 7. mem_context — auto-injected at session start
  // Recent context from previous sessions
  // ────────────────────────────────────────────

  async mem_context(
    projectOrInput: string | { project: string; limit?: number; detail?: ObservationDetail },
    limit = 20,
  ): Promise<CompactResult[]> {
    const project = typeof projectOrInput === "string" ? projectOrInput : projectOrInput.project;
    const detail = typeof projectOrInput === "string" ? "L2" : projectOrInput.detail ?? "L2";
    const resolvedLimit = typeof projectOrInput === "string" ? limit : projectOrInput.limit ?? 20;
    const observations = await this.store.context(project, resolvedLimit);

    return observations.map(o => this._formatCompact(o, detail, { score: o.strength }));
  }

  // ────────────────────────────────────────────
  // v0.7 — ginapse:// URI scheme + OpenViking-inspired navigation
  // (URI addressing, room-level L0/L1, scope resolution, planned search,
  //  session export)
  // ────────────────────────────────────────────

  // mem_resolve_uri — resolve a ginapse:// URI to its entity
  async mem_resolve_uri(uri: string): Promise<Record<string, unknown>> {
    if (uri === "ginapse://stats") {
      return { uri, kind: "stats", stats: await this.mem_stats() };
    }
    if (uri === "ginapse://health") {
      const stats = await this.mem_stats();
      return {
        uri, kind: "health",
        health: { status: "ok", observations: stats.total_observations, embedder: stats.embedder, ts: Date.now() },
      };
    }

    const m = /^ginapse:\/\/([^/]+)(?:\/(.*))?$/.exec(uri);
    if (!m) throw new Error(`Invalid URI: ${uri}`);
    const kind = m[1];
    const rest = m[2] ?? "";

    if (kind === "obs") {
      const observation = await this.mem_get_observation(rest);
      return { uri, kind: "observation", found: observation !== null, observation };
    }

    if (kind === "session") {
      const session = await this.store.getSession(rest);
      if (!session) return { uri, kind: "session", found: false, session: null, observations: [] };
      const obs = await this.store.timeline(session.id);
      return {
        uri, kind: "session", found: true, session,
        observations: obs.map(o => this._formatCompact(o, "L2", { score: o.strength })),
      };
    }

    if (kind === "project") {
      const parts = rest.split("/");
      if (parts.length >= 3 && parts[1] === "room") {
        const overview = await this.mem_room_overview({ project: parts[0], room: parts.slice(2).join("/"), detail: "L1" });
        return { ...overview, uri, kind: "room" };
      }
      if (parts.length !== 1 || !parts[0]) throw new Error(`Invalid URI: ${uri}`);
      const all = await this.store.getAll({ project: rest, limit: 1000 });
      const rooms = [...new Set(all.map(o => o.room).filter((r): r is string => !!r))].sort();
      return {
        uri, kind: "project", project: rest,
        observation_count: all.length,
        room_count: rooms.length,
        unroomed_count: all.filter(o => !o.room).length,
        rooms,
      };
    }

    throw new Error(`Invalid URI: ${uri}`);
  }

  // mem_room_overview — room-level L0 (abstract) / L1 (overview), OpenViking-style.
  // Extractive and deterministic: no LLM call. abstract = one-liner from the
  // latest observation; overview = top-5 by saliency with URIs.
  async mem_room_overview(input: { project: string; room?: string; detail?: ObservationDetail }): Promise<RoomListResult | RoomOverviewResult> {
    const all = await this.store.getAll({ project: input.project, limit: 1000 });

    if (!input.room) {
      const byRoom = new Map<string, Observation[]>();
      let unroomed = 0;
      for (const o of all) {
        if (!o.room) { unroomed++; continue; }
        const arr = byRoom.get(o.room) ?? [];
        arr.push(o);
        byRoom.set(o.room, arr);
      }
      const rooms: RoomSummary[] = [...byRoom.keys()].sort().map(room => {
        const obs = byRoom.get(room)!;
        const { abstract } = this._roomAbstract(room, obs);
        return { room, uri: roomURI(input.project, room), abstract, observation_count: obs.length };
      });
      return {
        project: input.project,
        uri: projectURI(input.project),
        room_count: rooms.length,
        unroomed_count: unroomed,
        rooms,
      };
    }

    const roomObs = all.filter(o => o.room === input.room)
      .sort((a, b) => a.created_at - b.created_at || (a.id < b.id ? -1 : 1));
    const { abstract, overview } = this._roomAbstract(input.room, roomObs);
    return {
      project: input.project,
      room: input.room,
      uri: roomURI(input.project, input.room),
      found: roomObs.length > 0,
      abstract,
      overview,
      observation_count: roomObs.length,
      observations: roomObs.map(o => this._formatCompact(o, input.detail ?? "L1", { score: o.strength })),
    };
  }

  private _roomAbstract(room: string, obs: Observation[]): { abstract: string; overview: string } {
    if (obs.length === 0) return { abstract: `${room}: empty`, overview: "" };
    const latest = obs.reduce((a, b) => (b.created_at > a.created_at || (b.created_at === a.created_at && b.id > a.id) ? b : a));
    const abstract = `${room}: ${obs.length} observation${obs.length === 1 ? "" : "s"}; latest: ${latest.title}`;
    const top = [...obs].sort((a, b) => b.saliency - a.saliency || (a.id < b.id ? -1 : 1)).slice(0, 5);
    const overview = top.map(o => `- ${o.title} (${o.type}) ${obsURI(o.id)}`).join("\n");
    return { abstract, overview };
  }

  // resolveRoomForQuery — TrieHI-light: match query tokens against room names
  // before vector ranking. Deterministic: max token-overlap, ties → room asc.
  async resolveRoomForQuery(query: string, project: string): Promise<string | null> {
    const all = await this.store.getAll({ project, limit: 1000 });
    const rooms = [...new Set(all.map(o => o.room).filter((r): r is string => !!r))].sort();
    if (rooms.length === 0) return null;
    const qTokens = query.toLowerCase().split(/[^a-z0-9]+/).filter(Boolean);
    let best: string | null = null;
    let bestScore = 0;
    for (const room of rooms) {
      const rTokens = room.toLowerCase().split(/[^a-z0-9]+/).filter(Boolean);
      let score = 0;
      for (const t of qTokens) {
        if (rTokens.some(rt => rt === t || rt.includes(t) || t.includes(rt))) score++;
      }
      if (score > bestScore) { bestScore = score; best = room; }
    }
    return bestScore > 0 ? best : null;
  }

  // mem_search_planned — OpenViking `search` (planned) vs `find` (direct):
  // round 1 scoped to the resolved room, escalates to project-wide when the
  // scoped round returns too few results.
  async mem_search_planned(input: MemSearchInput): Promise<SearchPlannedResult> {
    const limit = input.limit ?? 10;
    let resolvedRoom = input.room ?? null;
    if (!resolvedRoom && input.project) {
      resolvedRoom = await this.resolveRoomForQuery(input.query, input.project);
    }

    const rounds: PlannedRound[] = [];
    const results: CompactResult[] = [];
    const seen = new Set<string>();

    const runRound = async (room: string | null, scope: string) => {
      const flat = await this.mem_searchFlat({ ...input, limit, expand_episode: false, room: room ?? undefined });
      rounds.push({ scope, room, count: flat.length, top_score: flat.length > 0 ? flat[0].score : 0 });
      for (const r of flat) {
        if (!seen.has(r.id)) { seen.add(r.id); results.push(r); }
      }
    };

    if (resolvedRoom) {
      await runRound(resolvedRoom, "room");
    }
    if (results.length < Math.min(3, limit)) {
      await runRound(null, input.project ? "project" : "all");
    }

    const finalResults = results.slice(0, limit);

    // Reinforce + log like mem_search (async)
    this.scheduler.schedule(async () => {
      await Promise.all(finalResults.map(r => this.store.reinforce(r.id)));
      if (input.project) {
        const types = [...new Set(finalResults.map(r => r.type))];
        await this.store.logSearch(input.query, input.project, types);
      }
    });

    return {
      query: input.query,
      project: input.project ?? null,
      resolved_room: resolvedRoom,
      rounds,
      results: finalResults,
    };
  }

  // mem_session_export — session as an inspectable Markdown document
  // (OpenViking "sessions become files you can read"), addressed by
  // ginapse://session/<id>.
  async mem_session_export(sessionId: string): Promise<string> {
    const session = await this.store.getSession(sessionId);
    if (!session) throw new Error(`Session ${sessionId} not found`);
    const obs = await this.store.timeline(sessionId);
    const iso = (ts: number) => new Date(ts).toISOString();

    const lines: string[] = [
      `# Session ${session.id}`,
      "",
      `- URI: ${sessionURI(session.id)}`,
      `- Project: ${session.project}`,
      `- Agent: ${session.agent ?? "—"}`,
      `- Started: ${iso(session.started_at)}`,
      `- Ended: ${session.ended_at ? iso(session.ended_at) : "—"}`,
    ];
    if (session.goal) lines.push(`- Goal: ${session.goal}`);
    if (session.summary) lines.push(`- Summary: ${session.summary}`);
    if (session.discoveries) lines.push(`- Discoveries: ${session.discoveries}`);
    if (session.accomplished) lines.push(`- Accomplished: ${session.accomplished}`);
    if (session.next_steps) lines.push(`- Next steps: ${session.next_steps}`);
    if (session.files) lines.push(`- Files: ${session.files}`);
    lines.push("", `## Observations (${obs.length})`, "");
    for (const o of obs) {
      lines.push(
        `### ${o.title} (${o.type})`,
        `- URI: ${obsURI(o.id)}`,
        `- Created: ${iso(o.created_at)}`,
        `- Room: ${o.room ?? "—"}`,
        "",
        o.content,
        "",
      );
    }
    return lines.join("\n");
  }

  private _formatCompact(
    obs: Observation,
    detail: ObservationDetail,
    opts: { score: number; relation_context?: string },
  ): CompactResult {
    const base: CompactResult = {
      id: obs.id,
      uri: obsURI(obs.id),
      title: obs.title,
      type: obs.type,
      topic_key: obs.topic_key,
      room: obs.room,
      project: obs.project,
      detail,
      score: opts.score,
      strength: obs.strength,
      created_at: obs.created_at,
    };

    if (detail === "L0") {
      base.content = obs.content;
      base.verbatim = obs.verbatim;
      base.excerpt = buildExcerpt(obs.content, 150);
    } else if (detail === "L1") {
      base.excerpt = buildExcerpt(obs.content, 150);
    }

    if (opts.relation_context) base.relation_context = opts.relation_context;
    return base;
  }

  // ────────────────────────────────────────────
  // 8. mem_session_start
  // Returns session_id + previous context injection
  // ────────────────────────────────────────────

  async mem_session_start(project: string, agent?: string): Promise<SessionStartResult> {
    const session: Session = {
      id: generateId(),
      project,
      agent: agent ?? null,
      summary: null,
      goal: null,
      discoveries: null,
      accomplished: null,
      next_steps: null,
      files: null,
      beliefs_formed: [],
      episode_id: null,
      started_at: Date.now(),
      ended_at: null,
    };

    await this.store.saveSession(session);

    const previous_context = await this.mem_context(project, 15);

    return { session_id: session.id, previous_context };
  }

  // ────────────────────────────────────────────
  // 9. mem_session_end — v0.3 triggers async consolidation
  // ────────────────────────────────────────────

  async mem_session_end(input: string | { session_id: string; compress?: boolean; keepRounds?: number }): Promise<void> {
    const id = typeof input === "string" ? input : input.session_id;
    await this.store.updateSession(id, { ended_at: Date.now() });
    // v0.3: schedule consolidation
    const session = await this.store.getSession(id);
    if (session) {
      this.scheduler.schedule(async () => {
        const since = session.started_at;
        const result = await this._consolidator.consolidate(session.project, since);
        if (result.beliefs_formed > 0) {
          await this.store.updateSession(id, {
            beliefs_formed: [],
          });
        }
      });

      if (typeof input !== "string" && input.compress === true) {
        this.scheduler.schedule(async () => {
          await this._compaction?.compactSession(id, { keepRounds: input.keepRounds });
        });
      }
    }
  }

  // v0.6: session keep-alive
  async mem_session_keep_alive(session_id: string): Promise<{ expires_at: number } | null> {
    const now = Date.now();
    const touched = await this.store.touchSession(session_id, now);
    if (!touched) return null;
    return { expires_at: now + 30 * 60 * 1000 };
  }

  // v0.3: manual consolidation trigger
  async mem_consolidate(project: string, since?: number): Promise<ConsolidationResult> {
    const sinceMs = since ?? Date.now() - 30 * 24 * 60 * 60 * 1000;
    return this._consolidator.consolidate(project, sinceMs);
  }

  // v0.3: list beliefs
  async mem_beliefs(project: string, minConfidence = 0.5): Promise<Belief[]> {
    return this.store.listBeliefs(project, minConfidence);
  }

  // v0.5 — Auto-form beliefs
  async mem_find_beliefs(project: string): Promise<Belief[]> {
    return this._consolidator.findBeliefs(project);
  }

  // v0.5 — Project topology
  async mem_topology(project: string, opts: { refresh?: boolean } = {}): Promise<unknown> {
    if (!this._topology) throw new Error("ProjectTopology not initialized");
    return this._topology.computeWithRelations(project, opts.refresh ?? false);
  }

  // v0.5 — Knowledge growth
  async mem_growth(project: string, opts: { refresh?: boolean } = {}): Promise<unknown> {
    if (!this._topology) throw new Error("ProjectTopology not initialized");
    return this._topology.computeGrowthWithBeliefs(project, opts.refresh ?? false);
  }

  // v0.6 — explicit relation API
  async mem_link(input: { source_id: string; target_id: string; type: RelationType; strength?: number; evidence?: string }): Promise<Relation> {
    if (!this._relationService) throw new Error("RelationService not initialized");
    return this._relationService.link(input);
  }

  async mem_unlink(source_id: string, target_id: string): Promise<{ removed: number }> {
    if (!this._relationService) throw new Error("RelationService not initialized");
    return this._relationService.unlink(source_id, target_id);
  }

  async mem_relations(obsId: string): Promise<Relation[]> {
    if (!this._relationService) throw new Error("RelationService not initialized");
    return this._relationService.listFor(obsId);
  }

  // v0.6 — Project pack export/import
  async mem_export(project: string): Promise<string> {
    if (!this._packSerializer) throw new Error("ProjectPackSerializer not initialized");
    return JSON.stringify(await this._packSerializer.export(project));
  }

  async mem_import(packJson: string, targetProject?: string): Promise<unknown> {
    if (!this._packSerializer) throw new Error("ProjectPackSerializer not initialized");
    return this._packSerializer.import(JSON.parse(packJson), targetProject);
  }

  // v0.6 — Hierarchical retrieval
  async mem_hierarchical(query: string, opts: { project?: string; topK?: number; maxDepth?: number } = {}): Promise<unknown> {
    if (!this._hierarchicalRetriever) throw new Error("HierarchicalRetriever not initialized");
    return this._hierarchicalRetriever.retrieve(query, opts);
  }

  // v0.6 — Project compaction
  async mem_compact_project(project: string, opts: { threshold?: number; ageDays?: number; maxArchive?: number } = {}): Promise<unknown> {
    if (!this._compaction) throw new Error("ProjectCompaction not initialized");
    return this._compaction.compactProject(project, opts);
  }

  async mem_maybe_compact_project(project: string, opts: { threshold?: number; ageDays?: number; maxArchive?: number } = {}): Promise<unknown> {
    if (!this._compaction) throw new Error("ProjectCompaction not initialized");
    return this._compaction.maybeCompact(project, opts);
  }

  // v0.5 — Run an enrichment job
  async mem_enrich(
    project: string,
    type: "rescore_relations" | "extract_rationale" | "refresh_topology" | "re_embed",
    ratePerSec?: number,
  ): Promise<unknown> {
    if (!this._enrichment) throw new Error("GraphEnrichmentPipeline not initialized");
    return this._enrichment.runJob(project, type, ratePerSec);
  }

  // v0.5 — MemoryNavigator (free-text structural/rationale questions)
  async mem_navigate(
    project: string,
    question: string,
    opts: { target?: string; refresh?: boolean } = {},
  ): Promise<unknown> {
    if (!this._navigator) throw new Error("MemoryNavigator not initialized");
    return this._navigator.ask(project, question, opts);
  }

  // v0.3: get belief with evidence observations
  async mem_belief_get(id: string): Promise<{ belief: Belief; evidence: Observation[] } | null> {
    const belief = await this.store.getBelief(id);
    if (!belief) return null;
    const evidence = await Promise.all(
      belief.evidence_ids.map(obsId => this.store.getById(obsId))
    );
    return { belief, evidence: evidence.filter(Boolean) as Observation[] };
  }

  // v0.5 — Get belief with rationale chain derived from incoming rationale_for edges
  async mem_belief_with_rationale(id: string): Promise<{
    belief: Belief;
    evidence: Observation[];
    rationale_chain: Array<{ observation: Observation; relation_provenance: string; relation_confidence: number }>;
  } | null> {
    const belief = await this.store.getBelief(id);
    if (!belief) return null;
    const evidence = await Promise.all(
      belief.evidence_ids.map(obsId => this.store.getById(obsId))
    );
    const validEvidence = evidence.filter(Boolean) as Observation[];

    // Walk incoming rationale_for edges for each evidence observation
    const rationale_chain: Array<{ observation: Observation; relation_provenance: string; relation_confidence: number }> = [];
    for (const ev of validEvidence) {
      const incomingRels = await this.store.getRelations(ev.id);
      const rationaleRels = incomingRels.filter(r => r.type === "rationale_for");
      for (const rel of rationaleRels) {
        const reasonId = rel.source_id === ev.id ? rel.target_id : rel.source_id;
        const reasonObs = await this.store.getById(reasonId);
        if (reasonObs && !reasonObs.deleted_at) {
          rationale_chain.push({
            observation: reasonObs,
            relation_provenance: rel.provenance ?? "INFERRED",
            relation_confidence: rel.confidence ?? rel.strength,
          });
        }
      }
    }

    return { belief, evidence: validEvidence, rationale_chain };
  }

  // ────────────────────────────────────────────
  // 10. mem_session_summary — v0.3: link to episode_id
  // ────────────────────────────────────────────

  async mem_session_summary(input: SessionSummaryInput): Promise<SaveResult> {
    await this.store.updateSession(input.session_id, {
      summary: input.summary,
      goal: input.goal,
      discoveries: input.discoveries,
      accomplished: input.accomplished,
      next_steps: input.next_steps,
      files: input.files,
      ended_at: Date.now(),
    });

    // Also save as a searchable observation
    return this.mem_save({
      title: `Session summary: ${input.goal ?? "untitled"}`,
      type: "discovery",
      content: formatSessionSummary(input),
      topic_key: `session/${input.session_id}`,
      project: input.project,
      session_id: input.session_id,
      scope: "project",
    });
  }

  // ────────────────────────────────────────────
  // 11. mem_suggest_topic_key
  // Family heuristic matching Ginapse original
  // ────────────────────────────────────────────

  async mem_suggest_topic_key(type: ObsType, title: string): Promise<string> {
    const family = TOPIC_FAMILIES[type] ?? type;
    const slug = title
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-|-$/g, "")
      .slice(0, 50);
    return `${family}/${slug}`;
  }

  // ────────────────────────────────────────────
  // 12. mem_judge — resolves conflicts
  // Soft-deletes loser + cleans vectors + saves relation
  // ────────────────────────────────────────────

  async mem_judge(input: JudgeInput): Promise<void> {
    const { winner_id, loser_id, reason, relation_type = "supersedes" } = input;

    // For supersedes, soft-delete the loser
    if (relation_type === "supersedes") {
      await this.store.update(loser_id, { deleted_at: Date.now() });
      await this.vectors.delete([loser_id]);
    }

    await this.store.saveRelation({
      source_id: winner_id,
      target_id: loser_id,
      type: relation_type,
      strength: 1.0,
      evidence: reason,
      created_at: Date.now(),
      provenance: "USER",
      confidence: 1.0,
      extractor: "manual",
    });

    // For contradicts, increment contradiction_count on winner
    if (relation_type === "contradicts") {
      const winner = await this.store.getById(winner_id);
      if (winner) {
        await this.store.update(winner_id, {
          contradiction_count: winner.contradiction_count + 1,
        });
      }
      // Also trigger belief confidence decay if the loser is evidence for any belief
      await this._decayBeliefConfidence(loser_id, winner_id);
    }
  }

  private async _decayBeliefConfidence(contradictedObsId: string, contradictingObsId: string): Promise<void> {
    // Find beliefs that have the contradicted observation as evidence
    const contradictedObs = await this.store.getById(contradictedObsId);
    const project = contradictedObs?.project ?? "";
    const allBeliefs = await this.store.listBeliefs(project, 0);

    for (const belief of allBeliefs) {
      if (!belief.evidence_ids.includes(contradictedObsId)) continue;

      // v0.5 — base decay 0.10
      let decayAmount = 0.10;

      // v0.5 — Rationale-aware decay: if rationale supporting this evidence is contradicted,
      // add extra -0.10
      const supportingRationale = await this._findSupportingRationale(contradictedObsId);
      if (supportingRationale.some(r => r.contradicted_by.includes(contradictingObsId))) {
        decayAmount += 0.10;
      }

      const newConfidence = Math.max(0.10, belief.confidence - decayAmount);
      await this.store.updateBelief(belief.id, {
        confidence: newConfidence,
        contradicted_by: [...belief.contradicted_by, contradictingObsId],
        updated_at: Date.now(),
      });
    }
  }

  // v0.5 — Find rationale observations that support a given evidence observation
  private async _findSupportingRationale(evidenceId: string): Promise<Array<{ id: string; contradicted_by: string[] }>> {
    const incoming = await this.store.getRelations(evidenceId);
    const rationaleIds = incoming
      .filter(r => r.type === "rationale_for")
      .map(r => (r.source_id === evidenceId ? r.target_id : r.source_id));
    const result: Array<{ id: string; contradicted_by: string[] }> = [];
    for (const id of rationaleIds) {
      const obs = await this.store.getById(id);
      if (obs && !obs.deleted_at) {
        // Use contradiction_count as proxy; full rationale belief model is out of scope for v0.5
        const obsRelations = await this.store.getRelations(id);
        const contradictedBy = obsRelations
          .filter(r => r.type === "contradicts" && (r.source_id === id || r.target_id === id))
          .map(r => r.source_id === id ? r.target_id : r.source_id);
        result.push({ id, contradicted_by: contradictedBy });
      }
    }
    return result;
  }

  // v0.5 — Reinforce belief confidence when a new observation confirms its evidence
  async reinforceBeliefForObservation(obsId: string): Promise<void> {
    const obs = await this.store.getById(obsId);
    if (!obs) return;

    const allBeliefs = await this.store.listBeliefs(obs.project, 0);
    for (const belief of allBeliefs) {
      if (!belief.evidence_ids.includes(obsId)) continue;

      // Skip if this observation contradicts
      const incoming = await this.store.getRelations(obsId);
      const contradictsAnyEvidence = incoming.some(r =>
        r.type === "contradicts" && belief.evidence_ids.some(eid =>
          eid === (r.source_id === obsId ? r.target_id : r.source_id),
        )
      );
      if (contradictsAnyEvidence) continue;

      const newConfidence = Math.min(1.0, belief.confidence + 0.05);
      await this.store.updateBelief(belief.id, {
        confidence: newConfidence,
        updated_at: Date.now(),
      });
    }
  }

  // ────────────────────────────────────────────
  // 13. mem_compare — attributed similarity per palace level
  // Returns which branch explains the difference (json2vec layer)
  // ────────────────────────────────────────────

  async mem_compare(idA: string, idB: string): Promise<CompareResult> {
    const [obsA, obsB] = await Promise.all([
      this.store.getById(idA),
      this.store.getById(idB),
    ]);
    if (!obsA || !obsB) throw new Error("One or both observations not found");

    const [embA, embB] = await Promise.all([
      this.embedder.embed(obsA),
      this.embedder.embed(obsB),
    ]);

    const similarity = {
      global: cosineSim(embA.root, embB.root),
      wing: cosineSim(embA.wing, embB.wing),
      room: cosineSim(embA.room, embB.room),
      content: cosineSim(embA.drawer, embB.drawer),
    };

    // Which level explains the most divergence
    const diverges_in = (Object.entries(similarity) as [string, number][])
      .sort(([, a], [, b]) => a - b)[0][0];

    // Persist the verdict
    await this.store.saveRelation({
      source_id: idA,
      target_id: idB,
      type: "related",
      strength: similarity.global,
      evidence: `compared: diverges in ${diverges_in}`,
      created_at: Date.now(),
      provenance: "INFERRED",
      confidence: Math.min(0.90, Math.max(0.70, similarity.global)),
      extractor: "compare",
    });

    return { similarity, diverges_in };
  }

  // ────────────────────────────────────────────
  // 14. mem_related — graph traversal (NEW)
  // BFS over relations filtered by decay strength
  // ────────────────────────────────────────────

  async mem_related(id: string, opts: GraphOpts = { maxDepth: 2, minStrength: 0.2 }): Promise<GraphNode[]> {
    const visited = new Set<string>();
    const queue = [{ id, depth: 0 }];
    const subgraph: GraphNode[] = [];

    while (queue.length > 0) {
      const { id: current, depth } = queue.shift()!;
      if (visited.has(current) || depth > opts.maxDepth) continue;
      visited.add(current);

      const obs = await this.store.getById(current);
      if (!obs) continue;

      const relations = (await this.store.getRelations(current))
        .filter(r => r.strength * (r.confidence ?? r.strength) >= opts.minStrength) // v0.5 — effective edge weight
        .filter(r => !opts.types || opts.types.includes(r.type))
        .filter(r => !(opts.excludeAmbiguous ?? false) || (r.provenance ?? "INFERRED") !== "AMBIGUOUS")
        .filter(r => !opts.allowedProvenance || opts.allowedProvenance.includes(r.provenance ?? "INFERRED"))
        .filter(r => opts.minConfidence === undefined || (r.confidence ?? r.strength) >= opts.minConfidence);

      subgraph.push({ obs, relations });

      queue.push(...relations.map(r => ({ id: r.target_id, depth: depth + 1 })));
    }

    return subgraph;
  }

  // ────────────────────────────────────────────
  // 14b. mem_graph_expand — v0.4 manual graph traversal
  // ────────────────────────────────────────────

  async mem_graph_expand(id: string, depth: number): Promise<GraphNode[]> {
    return this.mem_related(id, { maxDepth: depth, minStrength: 0.2 });
  }

  // ────────────────────────────────────────────
  // 15. mem_capture_passive
  // Agent extracts learnings from its own output
  // No LLM call — structural extraction only
  // ────────────────────────────────────────────

  async mem_capture_passive(input: PassiveCaptureInput): Promise<SaveResult> {
    return this.mem_save({
      title: input.title,
      type: input.type ?? "discovery",
      content: input.text,
      verbatim: input.verbatim,
      project: input.project,
      session_id: input.session_id,
      scope: "project",
    });
  }

  // ────────────────────────────────────────────
  // 16. mem_current_project
  // Detects project from cwd — never errors
  // ────────────────────────────────────────────

  async mem_current_project(cwd: string): Promise<ProjectDetectResult> {
    // 5-case algorithm (mirrors Ginapse original)
    // 1. .ginapse/project file
    // 2. package.json name
    // 3. go.mod module name
    // 4. Cargo.toml name
    // 5. directory basename
    const name = await detectProjectName(cwd);
    return { project: name, confidence: name ? "high" : "low" };
  }

  // ────────────────────────────────────────────
  // 17. mem_stats
  // ────────────────────────────────────────────

  async mem_stats(project?: string): Promise<StatsResult> {
    const stats = await this.store.stats(project);
    return {
      ...stats,
      embedder: this.embedder.modelId(),
      embedder_dims: this.embedder.dimensions(),
    };
  }

  // ────────────────────────────────────────────
  // 18. mem_doctor
  // Read-only operational diagnostics
  // ────────────────────────────────────────────

  async mem_doctor(project: string): Promise<DoctorResult> {
    const stats = await this.store.stats(project);
    const session = await this.store.context(project, 1);
    const embedder = this.embedder.modelId();

    const issues: string[] = [];
    if (stats.avg_strength < 0.3) issues.push("Many memories are weak — consider reviewing archived items");
    if (stats.total_relations === 0 && stats.total_observations > 10)
      issues.push("No relations detected — graph layer inactive");

    return {
      status: issues.length === 0 ? "healthy" : "warnings",
      issues,
      stats,
      embedder,
      has_recent_session: session.length > 0,
    };
  }

  // ────────────────────────────────────────────
  // 19. mem_merge_projects (admin)
  // ────────────────────────────────────────────

  async mem_merge_projects(variants: string[], canonical: string): Promise<MergeResult> {
    let merged = 0;
    for (const variant of variants) {
      if (variant === canonical) continue;
      const obs = await this.store.getAll({ project: variant });
      for (const o of obs) {
        await this.store.update(o.id, { project: canonical, updated_at: Date.now() });
        merged++;
      }
    }
    return { merged, canonical };
  }

  // ────────────────────────────────────────────
  // mem_pin — mark/unmark a memory as pinned (immune to archiving)
  // ────────────────────────────────────────────

  async mem_pin(id: string, pinned: boolean, _reason?: string): Promise<void> {
    await this.store.update(id, { pinned });
  }

  // ────────────────────────────────────────────
  // Internal: decay job (runs on schedule)
  // CF: Cron Trigger / Local: system cron
  // ────────────────────────────────────────────

  async runDecayJob(): Promise<DecayJobResult> {
    const weak = await this.store.getWeak(0.5); // everything below 0.5 needs a check
    let archived = 0;
    let updated = 0;
    let skipped = 0;

    for (const obs of weak) {
      // Pinned memories are immune to archiving
      if (obs.pinned) { skipped++; continue; }

      const profile = DECAY_PROFILES[obs.type];
      const daysSinceAccess = (Date.now() - obs.last_accessed) / 86_400_000;
      const stability = Math.log(obs.access_count + 1) * profile.base_stability;
      const strength = Math.exp(-daysSinceAccess / Math.max(stability, 1));

      await this.store.updateDecay(obs.id, strength, obs.access_count, obs.last_accessed);
      updated++;

      if (strength < profile.archive_threshold) {
        await this.store.archive(obs.id);
        archived++;
      }
    }

    // Relations also decay (slower)
    // TODO: relation decay pass

    return { updated, archived, skipped };
  }

  // ────────────────────────────────────────────
  // Internal: detect relations after a new save
  // ────────────────────────────────────────────

  private async _detectRelations(obs: Observation, contentEmbedding: number[]): Promise<void> {
    const similar = await this.vectors.query(contentEmbedding, "drawer", {
      topK: 10,
      threshold: 0.80,
    });

    for (const match of similar) {
      if (match.id === obs.id) continue;

      const candidate = await this.store.getById(match.id);
      if (!candidate || candidate.deleted_at) continue;

      const { type, provenance, confidence } = inferRelationType(obs, candidate, match.score);
      if (!type) continue;

      await this.store.saveRelation({
        source_id: obs.id,
        target_id: match.id,
        type,
        strength: match.score,
        evidence: `auto: semantic similarity ${match.score.toFixed(3)}`,
        created_at: Date.now(),
        provenance,
        confidence,
        extractor: "auto-similarity",
      }).catch(() => { }); // ignore duplicate key errors
    }
  }
}

// ─────────────────────────────────────────────
// Private helpers
// ─────────────────────────────────────────────

export function cosineSim(a: number[], b: number[]): number {
  let dot = 0, normA = 0, normB = 0;
  for (let i = 0; i < a.length; i++) {
    dot += a[i] * b[i];
    normA += a[i] * a[i];
    normB += b[i] * b[i];
  }
  return dot / (Math.sqrt(normA) * Math.sqrt(normB) + 1e-8);
}

function inferRelationType(
  obs: Observation,
  candidate: Observation,
  score: number,
): { type: RelationType | null; provenance: RelationProvenance; confidence: number } {
  // Same topic_key → supersedes (clear type inference from domain)
  if (obs.topic_key && candidate.topic_key && obs.topic_key === candidate.topic_key)
    return { type: "supersedes", provenance: "EXTRACTED", confidence: 0.95 };

  // Same room + high similarity → extends (clear inference)
  if (obs.room && candidate.room && obs.room === candidate.room && score > 0.90)
    return { type: "extends", provenance: "EXTRACTED", confidence: Math.min(0.95, score) };

  // High similarity, ambiguous type → related, EXTRACTED
  if (score > 0.90)
    return { type: "related", provenance: "EXTRACTED", confidence: Math.min(0.95, score) };

  // Medium similarity → related, INFERRED
  if (score > 0.85)
    return { type: "related", provenance: "INFERRED", confidence: Math.min(0.85, score) };

  // Below threshold: do not persist by default
  return { type: null, provenance: "INFERRED", confidence: score };
}

function formatSessionSummary(input: SessionSummaryInput): string {
  return [
    `Goal: ${input.goal ?? "—"}`,
    `Discoveries: ${input.discoveries ?? "—"}`,
    `Accomplished: ${input.accomplished ?? "—"}`,
    `Next steps: ${input.next_steps ?? "—"}`,
    `Files: ${input.files ?? "—"}`,
  ].join("\n");
}

async function detectProjectName(cwd: string): Promise<string> {
  // Simplified — full 5-case algorithm in separate module
  return cwd.split("/").filter(Boolean).pop() ?? "unknown";
}

const TOPIC_FAMILIES: Partial<Record<ObsType, string>> = {
  architecture: "architecture",
  decision: "decision",
  bugfix: "bug",
  pattern: "pattern",
  config: "config",
  discovery: "discovery",
  learning: "learning",
};

// ─────────────────────────────────────────────
// Additional result types
// ─────────────────────────────────────────────

export interface CompactResult {
  id: string;
  uri: string; // ginapse://obs/<id> — v0.7 stable addressing
  title: string;
  type: ObsType;
  topic_key: string | null;
  room: string | null;
  project: string;
  detail: ObservationDetail;
  excerpt?: string;
  content?: string;
  verbatim?: string | null;
  score: number;
  strength: number;
  created_at: number;
  relation_context?: string;
}

export interface SessionStartResult {
  session_id: string;
  previous_context: CompactResult[];
}

// v0.7 — ginapse:// navigation (OpenViking-inspired)
export interface RoomSummary {
  room: string;
  uri: string;
  abstract: string;        // L0 — one-liner for relevance checks
  observation_count: number;
}

export interface RoomListResult {
  project: string;
  uri: string;
  room_count: number;
  unroomed_count: number;
  rooms: RoomSummary[];
}

export interface RoomOverviewResult {
  project: string;
  room: string;
  uri: string;
  found: boolean;
  abstract: string;        // L0
  overview: string;        // L1 — top observations with URIs
  observation_count: number;
  observations: CompactResult[];
}

export interface PlannedRound {
  scope: string;           // "room" | "project" | "all"
  room: string | null;
  count: number;
  top_score: number;
}

export interface SearchPlannedResult {
  query: string;
  project: string | null;
  resolved_room: string | null;
  rounds: PlannedRound[];
  results: CompactResult[];
}

export interface SessionSummaryInput {
  session_id: string;
  project: string;
  summary?: string;
  goal?: string;
  discoveries?: string;
  accomplished?: string;
  next_steps?: string;
  files?: string;
}

export interface JudgeInput {
  winner_id: string;
  loser_id: string;
  reason: string;
  relation_type?: "supersedes" | "contradicts" | "extends" | "related" | "caused_by";
}

export interface CompareResult {
  similarity: { global: number; wing: number; room: number; content: number };
  diverges_in: string;
}

export interface PassiveCaptureInput {
  title: string;
  text: string;
  verbatim?: string;
  type?: ObsType;
  project: string;
  session_id: string;
}

export interface ProjectDetectResult {
  project: string;
  confidence: "high" | "low";
}

export interface StatsResult extends StoreStats {
  embedder: string;
  embedder_dims: number;
}

export interface DoctorResult {
  status: "healthy" | "warnings";
  issues: string[];
  stats: StoreStats;
  embedder: string;
  has_recent_session: boolean;
}

export interface MergeResult {
  merged: number;
  canonical: string;
}

export interface DecayJobResult {
  updated: number;
  archived: number;
  skipped: number;
}
