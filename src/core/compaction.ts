import type { IEmbedder, IStore, IVectorStore } from "./interfaces";
import type { ObsType, Observation } from "./types";
import { ConsolidationPipeline } from "./consolidation";
import { hashObservation, buildExcerpt, generateId } from "./utils";

const DAY_MS = 24 * 60 * 60 * 1000;

export interface ProjectCompactionOptions {
  threshold?: number;
  ageDays?: number;
  maxArchive?: number;
  keepRounds?: number;
}

export interface ProjectCompactionResult {
  project: string;
  archived: number;
  extracted: number;
  beliefs_formed: number;
  compressed_blob: string;
}

export interface ExtractedMemory {
  category: "decision" | "learning" | "pattern" | "gotcha" | "question" | "reference" | "action" | "observation";
  title: string;
  content: string;
  type: ObsType;
}

export class MemoryExtractor {
  extract(text: string): ExtractedMemory[] {
    const lines = text
      .split(/\n+/)
      .map(line => line.trim())
      .filter(Boolean);

    const memories: ExtractedMemory[] = [];
    for (const line of lines) {
      const lower = line.toLowerCase();
      const category = this.categoryFor(lower);
      if (!category) continue;
      const content = line.replace(/^(decision|learning|pattern|gotcha|question|reference|action|observation)\s*[:\-]\s*/i, "");
      memories.push({
        category,
        title: buildExcerpt(content, 80),
        content,
        type: this.typeFor(category),
      });
    }
    return memories;
  }

  private categoryFor(line: string): ExtractedMemory["category"] | null {
    if (/^(decision|decided)\b/.test(line) || /\b(use|choose|chose)\b/.test(line)) return "decision";
    if (/^(learning|learned)\b/.test(line)) return "learning";
    if (/^pattern\b/.test(line) || /\balways\b/.test(line)) return "pattern";
    if (/^(gotcha|pitfall|edge case)\b/.test(line)) return "gotcha";
    if (/^(question|todo\?)\b/.test(line) || line.endsWith("?")) return "question";
    if (/^(reference|ref|rfc|http)\b/.test(line)) return "reference";
    if (/^(action|todo|next)\b/.test(line)) return "action";
    if (/^(observation|observed)\b/.test(line)) return "observation";
    return null;
  }

  private typeFor(category: ExtractedMemory["category"]): ObsType {
    switch (category) {
      case "decision": return "decision";
      case "learning": return "learning";
      case "pattern": return "pattern";
      case "gotcha": return "bugfix";
      case "reference": return "config";
      default: return "discovery";
    }
  }
}

export class ProjectCompaction {
  constructor(
    private store: IStore,
    private vectors: IVectorStore,
    private embedder: IEmbedder,
    private extractor = new MemoryExtractor(),
  ) { }

  async maybeCompact(project: string, opts: ProjectCompactionOptions = {}): Promise<ProjectCompactionResult | null> {
    const threshold = opts.threshold ?? 1_000;
    const observations = await this.store.getAll({ project, limit: 100_000 });
    if (observations.length <= threshold) return null;
    return this.compactProject(project, opts);
  }

  async compactProject(project: string, opts: ProjectCompactionOptions = {}): Promise<ProjectCompactionResult> {
    const ageDays = opts.ageDays ?? 30;
    const maxArchive = opts.maxArchive ?? 100;
    const cutoff = Date.now() - ageDays * DAY_MS;
    const observations = await this.store.getAll({ project, limit: 100_000 });
    const candidates = observations
      .filter(o => !o.archived_at && !o.deleted_at && !o.pinned)
      .filter(o => o.created_at < cutoff || o.access_count === 0)
      .sort((a, b) => a.access_count - b.access_count || a.created_at - b.created_at)
      .slice(0, maxArchive);

    const blob = candidates.map(o => `# ${o.title}\n${o.content}`).join("\n\n---\n\n");
    const extracted = await this.saveExtractedMemories(project, candidates, blob);

    for (const obs of candidates) {
      await this.store.archive(obs.id);
    }

    const consolidation = await new ConsolidationPipeline(this.store, this.vectors, this.embedder)
      .consolidate(project, cutoff);

    return {
      project,
      archived: candidates.length,
      extracted,
      beliefs_formed: consolidation.beliefs_formed,
      compressed_blob: blob,
    };
  }

  async compactSession(sessionId: string, opts: ProjectCompactionOptions = {}): Promise<ProjectCompactionResult | null> {
    const session = await this.store.getSession(sessionId);
    if (!session) return null;
    const keepRounds = opts.keepRounds ?? 10;
    const timeline = await this.store.timeline(sessionId);
    const toArchive = timeline.slice(0, Math.max(0, timeline.length - keepRounds));
    const blob = toArchive.map(o => `# ${o.title}\n${o.content}`).join("\n\n---\n\n");
    const extracted = await this.saveExtractedMemories(session.project, toArchive, blob);

    for (const obs of toArchive) {
      await this.store.archive(obs.id);
    }
    await this.store.updateSession(sessionId, {
      archived_at: Date.now(),
      compressed_blob: blob,
    } as Partial<typeof session>);

    return {
      project: session.project,
      archived: toArchive.length,
      extracted,
      beliefs_formed: 0,
      compressed_blob: blob,
    };
  }

  private async saveExtractedMemories(project: string, source: Observation[], blob: string): Promise<number> {
    const sourceSession = source[0]?.session_id ?? "compressed";
    let saved = 0;
    for (const memory of this.extractor.extract(blob)) {
      const hashInput = {
        title: memory.title,
        type: memory.type,
        content: memory.content,
        project,
        session_id: sourceSession,
      };
      const contentHash = await hashObservation(hashInput);
      const existing = await this.store.findByHash(contentHash, project, 0);
      if (existing) {
        await this.store.reinforce(existing.id);
        continue;
      }
      const now = Date.now();
      const obs: Observation = {
        id: generateId(),
        title: memory.title,
        type: memory.type,
        content: memory.content,
        verbatim: null,
        topic_key: `compressed/${memory.category}`,
        scope: "project",
        project,
        room: "compressed",
        session_id: sourceSession,
        agent: "memory-extractor",
        prompt_context: null,
        privacy: "public",
        content_hash: contentHash,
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
      await this.store.save(obs);
      const embs = await this.embedder.embed(obs);
      await this.vectors.insert(obs.id, embs);
      saved++;
    }
    return saved;
  }
}
